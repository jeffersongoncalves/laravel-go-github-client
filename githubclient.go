// Package githubclient is a small GitHub client for Laravel for Go: tri-state repo existence,
// repo metadata, default branch, branches (paginated), N.x version branches (GraphQL), raw
// file existence and JSON manifests. Network failures read as "unknown"; rate limits surface
// as *RateLimitError.
package githubclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"
)

// Config holds the package settings.
type Config struct {
	Token     string // GITHUB_TOKEN
	UserAgent string // GITHUB_USER_AGENT, default "laravel-github-client"
}

// DefaultConfig is the config without env vars.
func DefaultConfig() Config { return Config{UserAgent: "laravel-github-client"} }

// InvalidSlugError is returned for a slug that isn't owner/repo.
type InvalidSlugError struct{ Slug string }

func (e *InvalidSlugError) Error() string {
	return fmt.Sprintf("Invalid GitHub repository slug: [%s]. Expected the form 'owner/repo'.", e.Slug)
}

// RateLimitError is returned when GitHub rate limits the call.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("GitHub API rate limit hit; retry in %ds", int(e.RetryAfter.Seconds()))
}

// RepoStatus is a tri-state repo probe: only Gone (a definitive 404) is safe to prune on.
type RepoStatus int

const (
	Unknown RepoStatus = iota
	Exists
	Gone
)

func (s RepoStatus) String() string { return [...]string{"unknown", "exists", "gone"}[s] }

// Client is the GitHub client.
type Client struct {
	configure []func(cfg *Config)
	config    Config
}

// New returns the package. configure runs after the env vars.
func New(configure ...func(cfg *Config)) *Client {
	cfg := DefaultConfig()
	for _, c := range configure {
		c(&cfg)
	}
	return &Client{configure: configure, config: cfg}
}

// WithConfig returns a client with cfg as is.
func WithConfig(cfg Config) *Client { return &Client{config: cfg} }

// Register reads GITHUB_TOKEN and GITHUB_USER_AGENT.
func (c *Client) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := DefaultConfig()
	cfg.Token = env.String("GITHUB_TOKEN", "")
	cfg.UserAgent = env.String("GITHUB_USER_AGENT", cfg.UserAgent)
	for _, f := range c.configure {
		f(&cfg)
	}
	c.config = cfg
	app.Services(c)
	return nil
}

// From resolves the registered client.
func From(ctx context.Context) *Client { return laravel.ServicesOf[*Client](ctx) }

func (c *Client) base() *httpclient.Client {
	h := httpclient.UserAgent(c.config.UserAgent).Timeout(10 * time.Second)
	if c.config.Token != "" {
		h = h.Token(c.config.Token)
	}
	return h
}

func (c *Client) api() *httpclient.Client { return c.base().Accept("application/vnd.github+json") }

// send returns nil on a network failure and an error on a rate limit.
func send(res *httpclient.Response, err error) (*httpclient.Response, error) {
	if err != nil {
		return nil, nil
	}
	if err := rateLimited(res); err != nil {
		return nil, err
	}
	return res, nil
}

func ok(res *httpclient.Response) bool { return res != nil && res.Successful() }

// RepoStatus probes owner/repo.
func (c *Client) RepoStatus(ctx context.Context, slug string) (RepoStatus, error) {
	if err := validSlug(slug); err != nil {
		return Unknown, err
	}
	res, err := send(c.api().Get(ctx, "https://api.github.com/repos/"+slug))
	switch {
	case err != nil || res == nil:
		return Unknown, err
	case res.Status == http.StatusNotFound:
		return Gone, nil
	case res.Successful():
		return Exists, nil
	}
	return Unknown, nil
}

// FetchRepo returns the repo metadata, or nil when it can't be fetched.
func (c *Client) FetchRepo(ctx context.Context, slug string) (map[string]any, error) {
	if err := validSlug(slug); err != nil {
		return nil, err
	}
	res, err := send(c.api().Get(ctx, "https://api.github.com/repos/"+slug))
	if !ok(res) {
		return nil, err
	}
	var repo map[string]any
	_ = json.Unmarshal(res.Body, &repo)
	return repo, nil
}

// FetchDefaultBranch returns the default branch, or "" when unknown.
func (c *Client) FetchDefaultBranch(ctx context.Context, slug string) (string, error) {
	repo, err := c.FetchRepo(ctx, slug)
	branch, _ := repo["default_branch"].(string)
	return branch, err
}

// SubdirectoryHasReadme reports whether directory has a README.
func (c *Client) SubdirectoryHasReadme(ctx context.Context, slug, directory string) (bool, error) {
	if err := validSlug(slug); err != nil {
		return false, err
	}
	res, err := send(c.api().Get(ctx, "https://api.github.com/repos/"+slug+"/readme/"+encodePath(directory)))
	return ok(res), err
}

// FetchManifest returns a JSON file (object or array) from raw.githubusercontent.com, such
// as composer.json, or nil.
func (c *Client) FetchManifest(ctx context.Context, slug, branch, file string) (any, error) {
	if err := validSlug(slug); err != nil {
		return nil, err
	}
	res, err := send(c.base().Get(ctx, rawURL(slug, branch, file)))
	if !ok(res) {
		return nil, err
	}
	var manifest any
	_ = json.Unmarshal(res.Body, &manifest)
	switch manifest.(type) {
	case map[string]any, []any:
		return manifest, nil
	}
	return nil, nil
}

// FileExists HEADs a raw file.
func (c *Client) FileExists(ctx context.Context, slug, branch, file string) (bool, error) {
	if err := validSlug(slug); err != nil {
		return false, err
	}
	res, err := send(c.base().Head(ctx, rawURL(slug, branch, file)))
	return ok(res), err
}

// FetchBranches returns all branch names, following Link rel="next" up to maxPages of 100.
func (c *Client) FetchBranches(ctx context.Context, slug string, maxPages int) ([]string, error) {
	if err := validSlug(slug); err != nil {
		return nil, err
	}
	var names []string
	for page := 1; page <= maxPages; page++ {
		res, err := send(c.api().Query(url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}).
			Get(ctx, "https://api.github.com/repos/"+slug+"/branches"))
		if err != nil {
			return nil, err
		}
		if !ok(res) {
			break
		}
		var branches []struct{ Name string }
		_ = json.Unmarshal(res.Body, &branches)
		for _, b := range branches {
			names = append(names, b.Name)
		}
		if !strings.Contains(res.Header.Get("Link"), `rel="next"`) {
			break
		}
	}
	return names, nil
}

const versionBranchesQuery = `query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { refs(refPrefix: "refs/heads/", first: 100, query: ".x") { nodes { name } } } }`

// FetchVersionBranches returns the N.x branches (1.x, 2.x...) in one GraphQL call.
func (c *Client) FetchVersionBranches(ctx context.Context, slug string) ([]string, error) {
	if err := validSlug(slug); err != nil {
		return nil, err
	}
	owner, name, _ := strings.Cut(slug, "/")
	res, err := send(c.api().JSON(map[string]any{
		"query":     versionBranchesQuery,
		"variables": map[string]string{"owner": owner, "name": name},
	}).Post(ctx, "https://api.github.com/graphql"))
	if !ok(res) {
		return nil, err
	}
	var body struct {
		Data struct {
			Repository *struct {
				Refs struct{ Nodes []struct{ Name string } }
			}
		}
		Errors []struct{ Type string }
	}
	_ = json.Unmarshal(res.Body, &body)
	limited := body.Data.Repository == nil && res.Header.Get("X-RateLimit-Remaining") == "0"
	for _, e := range body.Errors {
		limited = limited || e.Type == "RATE_LIMITED"
	}
	if limited {
		return nil, &RateLimitError{RetryAfter: resetIn(res)}
	}
	var names []string
	if body.Data.Repository != nil {
		for _, n := range body.Data.Repository.Refs.Nodes {
			// ponytail: GraphQL query is a substring match, so keep only true .x suffixes.
			if strings.HasSuffix(n.Name, ".x") {
				names = append(names, n.Name)
			}
		}
	}
	return names, nil
}

var slugPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validSlug(slug string) error {
	owner, repo, found := strings.Cut(slug, "/")
	if !found || !slugPart.MatchString(owner) || !slugPart.MatchString(repo) {
		return &InvalidSlugError{Slug: slug}
	}
	return nil
}

func rawURL(slug, branch, file string) string {
	return "https://raw.githubusercontent.com/" + slug + "/" + encodePath(branch) + "/" + encodePath(file)
}

// encodePath rawurlencodes each path segment.
func encodePath(path string) string {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

func resetIn(res *httpclient.Response) time.Duration {
	reset, _ := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64)
	return max(time.Until(time.Unix(reset, 0)).Truncate(time.Second), time.Minute)
}

// rateLimited: a 403/429 with Retry-After or X-RateLimit-Remaining: 0 (at least 60s).
func rateLimited(res *httpclient.Response) error {
	if res.Status != http.StatusForbidden && res.Status != http.StatusTooManyRequests {
		return nil
	}
	retryAfter := res.Header.Get("Retry-After")
	if retryAfter == "" && res.Header.Get("X-RateLimit-Remaining") != "0" {
		return nil
	}
	if retryAfter == "" {
		return &RateLimitError{RetryAfter: resetIn(res)}
	}
	seconds, _ := strconv.Atoi(retryAfter)
	return &RateLimitError{RetryAfter: max(time.Duration(seconds)*time.Second, time.Minute)}
}
