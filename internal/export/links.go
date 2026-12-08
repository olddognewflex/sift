package export

import (
	"context"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
)

// links turns finding locations into links to the audited commit on the
// repository's origin remote. The zero value links nothing.
type links struct {
	base   string // https://host/owner/repo, or "" for no links
	commit string
}

var hexCommit = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// newLinks reads the repository's origin remote, unless its commit cannot
// be browsed anyway. It never fails: without a usable remote it links
// nothing.
func newLinks(ctx context.Context, r contract.Repository) links {
	if !hexCommit.MatchString(r.Commit) {
		return links{}
	}
	return links{base: remoteBase(ctx, r.Path), commit: r.Commit}
}

// info is the issue info for a finding, with location links when the
// finding was audited at the linked commit. A revision that includes
// uncommitted content (<commit>+worktree.<digest>) never matches.
func (l links) info(it report.Item, runID, fp string) report.IssueInfo {
	info := report.IssueInfo{RunID: runID, Fingerprint: fp}
	if l.base != "" && it.SourceRevision == l.commit {
		info.LocationURL = l.url
	}
	return info
}

// url links a location with GitHub-style line anchors (#L5, #L5-L9), or
// GitLab's (/-/blob/..., #L5-9) on a GitLab host.
func (l links) url(loc contract.Location) string {
	if !contract.ValidRelPath(loc.Path) || loc.StartLine < 1 {
		return ""
	}
	segs := strings.Split(loc.Path, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	blob, rangeSep := "/blob/", "-L"
	if gitLabBase(l.base) {
		blob, rangeSep = "/-/blob/", "-"
	}
	u := l.base + blob + l.commit + "/" + strings.Join(segs, "/") + "#L" + strconv.Itoa(loc.StartLine)
	if loc.EndLine > loc.StartLine {
		u += rangeSep + strconv.Itoa(loc.EndLine)
	}
	return u
}

// gitLabBase reports whether a web base is on gitlab.com or a host named
// gitlab.<domain>, the usual name of a self-managed GitLab.
func gitLabBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "gitlab.com" || strings.HasPrefix(h, "gitlab.")
}

// remoteBase returns the web base of the repository's origin remote, or ""
// when there is none or git fails. The remote URL itself may hold
// credentials, so it is never returned or printed.
func remoteBase(ctx context.Context, repo string) string {
	ceiling := filepath.Dir(filepath.Clean(repo))
	// Git splits the ceiling on the list separator, which nothing escapes.
	if !filepath.IsAbs(repo) || strings.ContainsRune(ceiling, filepath.ListSeparator) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "remote", "get-url", "origin")
	// An inherited GIT_DIR (say, from a hook) would read another
	// repository's remote.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"}, k)
	})
	// Without a ceiling, a checkout removed but for its directory (say, a
	// deinitialized submodule) would read the enclosing repository's
	// remote, and pair it with the audited commit and paths.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0",
		"GIT_CEILING_DIRECTORIES="+ceiling)
	cmd.WaitDelay = time.Second // a child holding stdout open cannot outlast the timeout
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return webBase(strings.TrimSpace(string(out)))
}

var (
	scpRemote = regexp.MustCompile(`^(?:[^@/\s]+@)?([A-Za-z0-9.-]+):(.+)$`)
	dnsName   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)
)

// sshHosts are SSH-only endpoints of a web host, such as GitHub's and
// GitLab's SSH over port 443.
var sshHosts = map[string]string{"ssh.github.com": "github.com", "altssh.gitlab.com": "gitlab.com"}

// noBlobHosts serve files at URLs other than GitHub's
// /blob/<commit>/<path>#L<n>, so their remotes get no links (as do
// *.visualstudio.com hosts).
var noBlobHosts = []string{"bitbucket.org", "dev.azure.com", "ssh.dev.azure.com"}

// webBase converts a remote URL (scp-style host:owner/repo, ssh://,
// http:// or https://) to https://host/owner/repo, or "" when it is not
// one. It is rebuilt from the host and path alone, so credentials, query
// and fragment never reach it; ssh ports are dropped.
func webBase(remote string) string {
	var host, port, p string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		switch strings.ToLower(u.Scheme) {
		case "ssh":
			host = u.Hostname()
		case "http", "https":
			host, port = u.Hostname(), u.Port()
		default:
			return ""
		}
		p = u.Path
	} else if m := scpRemote.FindStringSubmatch(remote); m != nil {
		host, p = m[1], m[2]
		// Not a URL, so a query or fragment would be kept as path data,
		// and could hold a token (o/r.git?access_token=...).
		if strings.ContainsAny(p, "?#") {
			return ""
		}
	} else {
		return ""
	}
	// The host goes into Markdown links unescaped, so it must be a plain
	// DNS name: no IP literals, and a dot, which rules out drive letters
	// (C:/x) and ssh host aliases.
	host = strings.ToLower(host)
	if web, ok := sshHosts[host]; ok && port == "" {
		host = web
	}
	if !dnsName.MatchString(host) || !strings.Contains(host, ".") || net.ParseIP(host) != nil ||
		slices.Contains(noBlobHosts, host) || strings.HasSuffix(host, ".visualstudio.com") {
		return ""
	}
	if port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return ""
		}
		host += ":" + port
	}
	segs := strings.Split(strings.TrimSuffix(strings.Trim(p, "/"), ".git"), "/")
	if len(segs) < 2 {
		return ""
	}
	for i, s := range segs {
		// "@" or ":" means a credential was taken for the path, as in
		// user.name:token@host/o/r (read as scp-style host user.name).
		if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "~") || strings.ContainsAny(s, "@:") {
			return ""
		}
		segs[i] = url.PathEscape(s)
	}
	return "https://" + host + "/" + strings.Join(segs, "/")
}
