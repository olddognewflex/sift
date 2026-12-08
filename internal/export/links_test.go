package export

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/testutil"
)

func TestWebBase(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:o/r.git":                      "https://github.com/o/r",
		"git@github.com:o/r":                          "https://github.com/o/r",
		"github.com:o/r.git":                          "https://github.com/o/r",
		"ssh://git@github.com:2222/o/r.git":           "https://github.com/o/r",
		"ssh://github.com/o/r":                        "https://github.com/o/r",
		"https://x:token@github.com/o/r.git":          "https://github.com/o/r",
		"https://gitlab.example.com:8443/o/r.git":     "https://gitlab.example.com:8443/o/r",
		"http://gitlab.com/group/sub/r.git":           "https://gitlab.com/group/sub/r",
		"git@gitlab.com:group/sub/team/r.git":         "https://gitlab.com/group/sub/team/r",
		"https://github.com/o/r/":                     "https://github.com/o/r",
		"https://github.com/o/r.git/":                 "https://github.com/o/r",
		"HTTPS://GitHub.COM/o/r.git":                  "https://github.com/o/r",
		"https://github.com/o/r.git?ref=main#frag":    "https://github.com/o/r",
		"https://github.com/o/my%20repo":              "https://github.com/o/my%20repo",
		"/home/u/r.git":                               "",
		"../r":                                        "",
		`C:\r`:                                        "",
		"C:/src/r":                                    "",
		"file:///home/u/r.git":                        "",
		"git://github.com/o/r.git":                    "",
		"https://github.com/r.git":                    "",
		"git@github.com:r.git":                        "",
		"https:///o/r":                                "",
		"https://localhost:8080/o/r":                  "",
		"github-work:o/r":                             "",
		"git@bitbucket.org:o/r.git":                   "",
		"https://dev.azure.com/org/project/_git/r":    "",
		"git@ssh.dev.azure.com:v3/org/project/r":      "",
		"https://org.visualstudio.com/project/_git/r": "",
		"https://github.com/o/../r":                   "",
		"https://github.com/~u/r":                     "",
		"https://github.com/o//r":                     "",
		"first.last:ghp_TOKEN@github.com/o/r":         "",
		"me.x:tok@host.io/o/r.git":                    "",
		"https://evil.io)<b>x</b>/o/r":                "",
		`https://a.io"onmouseover=x/o/r`:              "",
		"ssh://evil.io)<i>/o/r":                       "",
		"ssh://git@[2001:db8::1.2.3.4]:22/o/r":        "",
		"https://[::1]:8080/o/r":                      "",
		"https://192.168.1.10/o/r":                    "",
		"git@10.0.0.1:o/r.git":                        "",
		"https://x@github.com:/o/r":                   "https://github.com/o/r",
		"ssh://git@ssh.github.com:443/o/r.git":        "https://github.com/o/r",
		"git@ssh.github.com:o/r.git":                  "https://github.com/o/r",
		"ssh://git@altssh.gitlab.com:443/g/r.git":     "https://gitlab.com/g/r",
		"git@github.com:o/r.git?access_token=VALUE":   "",
		"git@github.com:o/r#VALUE":                    "",
		"https://github.com:99999/o/r":                "",
		"not a url":                                   "",
		"":                                            "",
	} {
		got := webBase(remote)
		if got != want {
			t.Errorf("webBase(%q) = %q, want %q", remote, got, want)
		}
		if strings.Contains(strings.ToLower(got), "tok") || strings.ContainsAny(got, "?#@)<>\"' ") {
			t.Errorf("webBase(%q) = %q leaks credentials, query or fragment", remote, got)
		}
	}
}

// A remote whose host could break out of a Markdown link gets no links.
func TestHostileRemoteNotLinked(t *testing.T) {
	sha := strings.Repeat("e", 40)
	it := report.Item{Finding: contract.Finding{SourceRevision: sha, Locations: []contract.Location{{Path: "a.go", StartLine: 1, EndLine: 1}}}}
	for _, remote := range []string{"https://evil.io)<b>x</b>/o/r", `https://a.io"onmouseover=x/o/r`, "ssh://evil.io)<i>/o/r"} {
		info := links{base: webBase(remote), commit: sha}.info(it, "run1", "sift-x")
		if body := report.IssueBody(it, info); strings.Contains(body, "evil") || strings.Contains(body, "onmouseover") {
			t.Errorf("%q: body links the remote:\n%s", remote, body)
		}
	}
}

func TestLocationURL(t *testing.T) {
	sha := strings.Repeat("a", 40)
	l := links{base: "https://github.com/o/r", commit: sha}
	prefix := "https://github.com/o/r/blob/" + sha + "/"
	for _, tc := range []struct {
		loc  contract.Location
		want string
	}{
		{contract.Location{Path: "stats.go", StartLine: 5, EndLine: 5}, prefix + "stats.go#L5"},
		{contract.Location{Path: "stats.go", StartLine: 5}, prefix + "stats.go#L5"},
		{contract.Location{Path: "pkg/stats.go", StartLine: 5, EndLine: 9}, prefix + "pkg/stats.go#L5-L9"},
		{contract.Location{Path: "my dir/a b.go", StartLine: 1, EndLine: 1}, prefix + "my%20dir/a%20b.go#L1"},
		{contract.Location{Path: "f(x).go", StartLine: 2, EndLine: 2}, prefix + "f%28x%29.go#L2"},
		{contract.Location{Path: "a`b.go", StartLine: 3, EndLine: 3}, prefix + "a%60b.go#L3"},
		{contract.Location{Path: "../x.go", StartLine: 1, EndLine: 1}, ""},
		{contract.Location{Path: "/etc/passwd", StartLine: 1, EndLine: 1}, ""},
		{contract.Location{Path: "stats.go", StartLine: 0, EndLine: 0}, ""},
	} {
		if got := l.url(tc.loc); got != tc.want {
			t.Errorf("url(%+v) = %q, want %q", tc.loc, got, tc.want)
		}
	}
	for base, want := range map[string]string{
		"https://gitlab.com/g/sub/r":          "https://gitlab.com/g/sub/r/-/blob/" + sha + "/pkg/a.go#L5-9",
		"https://gitlab.example.com:8443/g/r": "https://gitlab.example.com:8443/g/r/-/blob/" + sha + "/pkg/a.go#L5-9",
		"https://code.example.com/g/r":        "https://code.example.com/g/r/blob/" + sha + "/pkg/a.go#L5-L9",
		"https://notgitlab.com/g/r":           "https://notgitlab.com/g/r/blob/" + sha + "/pkg/a.go#L5-L9",
	} {
		got := links{base: base, commit: sha}.url(contract.Location{Path: "pkg/a.go", StartLine: 5, EndLine: 9})
		if got != want {
			t.Errorf("range on %s = %q, want %q", base, got, want)
		}
	}
	if got := (links{base: "https://gitlab.com/g/r", commit: sha}).url(contract.Location{Path: "a.go", StartLine: 3, EndLine: 3}); got != "https://gitlab.com/g/r/-/blob/"+sha+"/a.go#L3" {
		t.Errorf("GitLab single line: %q", got)
	}
	sha256 := strings.Repeat("b", 64)
	if got := (links{base: "https://h.io/o/r", commit: sha256}).url(contract.Location{Path: "x.go", StartLine: 1, EndLine: 1}); got != "https://h.io/o/r/blob/"+sha256+"/x.go#L1" {
		t.Errorf("64-hex commit: %q", got)
	}
}

func TestLinksInfo(t *testing.T) {
	sha := strings.Repeat("c", 40)
	l := links{base: "https://github.com/o/r", commit: sha}
	item := func(rev string) report.Item {
		return report.Item{Finding: contract.Finding{SourceRevision: rev}}
	}
	info := l.info(item(sha), "run1", "sift-x")
	if info.RunID != "run1" || info.Fingerprint != "sift-x" || info.LocationURL == nil {
		t.Errorf("info at the linked commit = %+v, want a LocationURL", info)
	}
	for _, rev := range []string{sha + "+worktree.0123", strings.Repeat("d", 40), ""} {
		if l.info(item(rev), "run1", "sift-x").LocationURL != nil {
			t.Errorf("revision %q must not be linked", rev)
		}
	}
	if (links{commit: sha}).info(item(sha), "run1", "sift-x").LocationURL != nil {
		t.Error("an empty base must not link")
	}
	// newLinks reads no remote for a commit that cannot be browsed.
	repo := remoteRepo(t, "https://github.com/o/r.git")
	for _, commit := range []string{strings.Repeat("a", 39), strings.Repeat("g", 40), "rev1", sha + "+worktree.0123"} {
		if got := newLinks(context.Background(), contract.Repository{Path: repo, Commit: commit}); got != (links{}) {
			t.Errorf("newLinks(commit %q) = %+v, want none", commit, got)
		}
	}
	if got := newLinks(context.Background(), contract.Repository{Path: repo, Commit: sha}); got != l {
		t.Errorf("newLinks = %+v, want %+v", got, l)
	}
}

// remoteRepo is a git repository whose origin is remote ("" for none),
// read with no user or system git config.
func remoteRepo(t *testing.T, remote string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := testutil.GitRepo(t, map[string]string{"a.go": "package a\n"})
	if remote != "" {
		testutil.Git(t, repo, "remote", "add", "origin", remote)
	}
	return repo
}

func TestRemoteBaseNeverFails(t *testing.T) {
	ctx := context.Background()
	withCreds := remoteRepo(t, "https://x:s3cret@github.com/o/r.git")
	if got := remoteBase(ctx, withCreds); got != "https://github.com/o/r" {
		t.Errorf("credentials: %q", got)
	}
	if got := remoteBase(ctx, remoteRepo(t, "")); got != "" {
		t.Errorf("no origin: %q", got)
	}
	if got := remoteBase(ctx, filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Errorf("missing dir: %q", got)
	}
	if got := remoteBase(ctx, "/a"+string(filepath.ListSeparator)+"b/repo"); got != "" {
		t.Errorf("list separator in path: %q", got)
	}
	if got := remoteBase(ctx, "relative/repo"); got != "" {
		t.Errorf("relative path: %q", got)
	}
	// A directory left by a removed nested checkout must not read the
	// enclosing repository's remote.
	parent := remoteRepo(t, "https://github.com/parent/x.git")
	child := filepath.Join(parent, "vendor", "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := remoteBase(ctx, child); got != "" {
		t.Errorf("empty subdirectory of a repo: %q", got)
	}
	// An inherited GIT_DIR must not make git read another repository.
	other := remoteRepo(t, "https://github.com/other/x.git")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	if got := remoteBase(ctx, withCreds); got != "https://github.com/o/r" {
		t.Errorf("with GIT_DIR set elsewhere: %q", got)
	}
	t.Setenv("PATH", t.TempDir())
	if got := remoteBase(ctx, withCreds); got != "" {
		t.Errorf("git missing: %q", got)
	}
}
