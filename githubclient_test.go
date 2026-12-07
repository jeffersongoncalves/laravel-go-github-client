package githubclient_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	gh "github.com/jeffersongoncalves/laravel-go-github-client"
)

func setup(t *testing.T) (*laraveltest.Client, context.Context, *gh.Client) {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{gh.New()}},
		laraveltest.Env(map[string]string{"GITHUB_TOKEN": "tok"}))
	ctx := client.Context()
	return client, ctx, gh.From(ctx)
}

func TestRepoStatusAndMetadata(t *testing.T) {
	client, ctx, c := setup(t)
	fake := httpclienttest.New(client).
		Respond("https://api.github.com/repos/acme/gone", httpclienttest.Status(404)).
		Respond("https://api.github.com/repos/acme/flaky", httpclienttest.Status(502)).
		Respond("https://api.github.com/repos/acme/app", httpclienttest.JSON(map[string]any{"default_branch": "main"}))

	for slug, want := range map[string]gh.RepoStatus{"acme/app": gh.Exists, "acme/gone": gh.Gone, "acme/flaky": gh.Unknown} {
		if got, err := c.RepoStatus(ctx, slug); got != want || err != nil {
			t.Errorf("RepoStatus(%s) = %v, %v", slug, got, err)
		}
	}
	if branch, err := c.FetchDefaultBranch(ctx, "acme/app"); branch != "main" || err != nil {
		t.Errorf("default branch = %q, %v", branch, err)
	}
	var invalid *gh.InvalidSlugError
	if _, err := c.RepoStatus(ctx, "not a slug"); !errors.As(err, &invalid) {
		t.Errorf("invalid slug = %v", err)
	}

	sent := fake.Sent()[0]
	if !sent.HasHeader("Authorization", "Bearer tok") || !sent.HasHeader("User-Agent", "laravel-github-client") {
		t.Error("missing auth or user agent")
	}
}

func TestBranchesPaginateAndVersionBranchesFilter(t *testing.T) {
	client, ctx, c := setup(t)
	httpclienttest.New(client).
		Respond("*/branches?page=1&per_page=100", httpclienttest.JSON([]map[string]string{{"name": "main"}, {"name": "1.x"}}).
			WithHeader("Link", `<https://x?page=2>; rel="next"`)).
		Respond("*/branches?page=2&per_page=100", httpclienttest.JSON([]map[string]string{{"name": "2.x"}})).
		Respond("https://api.github.com/graphql", httpclienttest.JSON(map[string]any{"data": map[string]any{"repository": map[string]any{
			"refs": map[string]any{"nodes": []map[string]string{{"name": "1.x"}, {"name": "2.x"}, {"name": "fix.xyz"}}},
		}}}))

	if got, err := c.FetchBranches(ctx, "acme/app", 10); !slices.Equal(got, []string{"main", "1.x", "2.x"}) || err != nil {
		t.Errorf("branches = %v, %v", got, err)
	}
	if got, err := c.FetchVersionBranches(ctx, "acme/app"); !slices.Equal(got, []string{"1.x", "2.x"}) || err != nil {
		t.Errorf("version branches = %v, %v", got, err)
	}
}

func TestRawFilesAndRateLimits(t *testing.T) {
	client, ctx, c := setup(t)
	fake := httpclienttest.New(client).
		Respond("https://raw.githubusercontent.com/acme/app/main/composer.json", httpclienttest.JSON(map[string]any{"name": "acme/app"})).
		Respond("https://raw.githubusercontent.com/acme/app/main/missing.txt", httpclienttest.Status(404)).
		Respond("https://api.github.com/repos/acme/limited", httpclienttest.Status(403).WithHeader("Retry-After", "120"))

	manifest, err := c.FetchManifest(ctx, "acme/app", "main", "composer.json")
	if m, _ := manifest.(map[string]any); err != nil || m["name"] != "acme/app" {
		t.Errorf("manifest = %v, %v", manifest, err)
	}
	if exists, err := c.FileExists(ctx, "acme/app", "main", "missing.txt"); exists || err != nil {
		t.Errorf("missing file = %v, %v", exists, err)
	}
	var limit *gh.RateLimitError
	if _, err := c.RepoStatus(ctx, "acme/limited"); !errors.As(err, &limit) || limit.RetryAfter != 120*time.Second {
		t.Errorf("rate limit = %v", err)
	}
	if fake.Sent()[1].Method != "HEAD" {
		t.Errorf("method = %s", fake.Sent()[1].Method)
	}
}
