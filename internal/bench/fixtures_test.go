package bench

import (
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
	"github.com/olddognewflex/sift/internal/inventory"
)

const fixturesDir = "testdata/fixtures"

// Totals across all benchmark fixtures. Changing a key changes these on
// purpose; an accidental edit fails here.
const (
	wantDefects = 22
	wantDecoys  = 14
	wantKnown   = 12
)

func loadBenchFixtures(t *testing.T) []Fixture {
	t.Helper()
	fs, err := LoadFixtures(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestBenchFixturesLoad(t *testing.T) {
	fs := loadBenchFixtures(t)
	var names []string
	for _, f := range fs {
		names = append(names, f.Name)
	}
	if want := []string{"invoicer", "jobrunner", "ledger", "shortlink", "stockroom"}; !slices.Equal(names, want) {
		t.Fatalf("fixtures: got %v, want %v", names, want)
	}
}

func TestBenchFixturesCoverage(t *testing.T) {
	type tally struct{ defects, decoys, known int }
	byCategory := map[contract.Category]*tally{}
	for _, r := range contract.Reviewers {
		byCategory[r.Category] = &tally{}
	}
	var total tally
	for _, f := range loadBenchFixtures(t) {
		var own tally
		for _, e := range f.Key.Entries {
			c := byCategory[e.Category]
			switch e.Kind {
			case KindDefect:
				c.defects++
				own.defects++
			case KindDecoy:
				c.decoys++
				own.decoys++
			case KindKnown:
				own.known++
			}
		}
		if own.defects < 1 || own.decoys < 1 {
			t.Errorf("%s: needs at least one defect and one decoy, has %d and %d", f.Name, own.defects, own.decoys)
		}
		total.defects += own.defects
		total.decoys += own.decoys
		total.known += own.known
	}
	for _, r := range contract.Reviewers {
		if c := byCategory[r.Category]; c.defects < 1 || c.decoys < 1 {
			t.Errorf("reviewer %s: needs at least one defect and one decoy, has %d and %d", r.Category, c.defects, c.decoys)
		}
	}
	if total.defects != wantDefects || total.decoys != wantDecoys || total.known != wantKnown {
		t.Errorf("totals: got %d defects, %d decoys, %d known; want %d, %d, %d",
			total.defects, total.decoys, total.known, wantDefects, wantDecoys, wantKnown)
	}
}

// An opt-in reviewer runs only on fixtures whose key scores it; the
// default reviewers run everywhere.
func TestFixtureConfigReviewers(t *testing.T) {
	cfg := config.Default()
	cfg.Audit.Reviewers = contract.ReviewerNames()
	want := map[string][]string{
		"invoicer":  {"architecture", "correctness"},
		"jobrunner": {"architecture", "correctness"},
		"ledger":    {"architecture", "correctness"},
		"shortlink": {"architecture", "correctness", "instructions"},
		"stockroom": {"architecture", "correctness", "testing"},
	}
	for _, f := range loadBenchFixtures(t) {
		if got := fixtureConfig(cfg, f).Audit.Reviewers; !slices.Equal(got, want[f.Name]) {
			t.Errorf("%s: reviewers %v, want %v", f.Name, got, want[f.Name])
		}
	}
	if !slices.Equal(cfg.Audit.Reviewers, contract.ReviewerNames()) {
		t.Errorf("fixtureConfig modified its input: %v", cfg.Audit.Reviewers)
	}
}

// The budget figures in docs/benchmark.md and the Makefile come from this
// estimate (claude-code, default settings, one trial); update them with it.
func TestBenchEstimateMatchesDocs(t *testing.T) {
	cfg := config.Default()
	cfg.Audit.Reviewers = contract.ReviewerNames()
	var per []contract.CostEstimate
	for _, f := range loadBenchFixtures(t) {
		per = append(per, cost.ForAudit(fixtureConfig(cfg, f), len(f.Files), true))
	}
	high := cost.Total(per...).HighUSD
	if math.Abs(high-34.10) > 1e-9 || RecommendedBudget(high, cfg) != 52 {
		t.Errorf("high estimate $%.2f, recommended budget $%.0f; docs say $34.10 and $52", high, RecommendedBudget(high, cfg))
	}
}

// copyFixtureRepo writes a fixture's files into a fresh temp dir.
func copyFixtureRepo(t *testing.T, name string) string {
	t.Helper()
	fs, err := LoadFixtures(fixturesDir, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for p, content := range fs[0].Files {
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// needTool skips the test, saying why, when a tool is not on the PATH.
func needTool(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Logf("%s not on PATH; skipping this fixture check", name)
		t.SkipNow()
	}
}

func runTool(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

// The Go fixture is a standalone module with no dependencies; it must
// compile and vet cleanly so findings are about its logic, not its syntax.
func TestBenchFixtureLedgerVets(t *testing.T) {
	needTool(t, "go")
	dir := copyFixtureRepo(t, "ledger")
	runTool(t, dir, []string{"GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off", "GOTOOLCHAIN=local"}, "go", "vet", "./...")
}

func TestBenchFixtureShortlinkVets(t *testing.T) {
	needTool(t, "go")
	dir := copyFixtureRepo(t, "shortlink")
	runTool(t, dir, []string{"GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off", "GOTOOLCHAIN=local"}, "go", "vet", "./...")
}

// The stockroom key says which behavior its suite checks. Break each one:
// the suite must still pass for a defect and must fail for a decoy.
func TestBenchFixtureStockroomSuite(t *testing.T) {
	needTool(t, "go")
	env := []string{"GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off", "GOTOOLCHAIN=local"}
	tests := []struct {
		name           string
		file, old, new string
		args           []string
		wantFail       bool
	}{
		{name: "unchanged", args: []string{"./..."}},
		{name: "E-D1", file: "stock/store.go", old: "\tdelete(s.holds, id)\n", args: []string{"./..."}},
		{name: "E-D2", file: "stock/store.go", old: "now.Before(h.ExpiresAt)", new: "now.After(h.ExpiresAt)", args: []string{"./..."}},
		{name: "E-D3", file: "reorder/minmax.go", old: "m.Max - free", new: "m.Max + free", args: []string{"./..."}},
		{name: "E-D4", file: "stock/store.go", old: "\t\tdelete(s.holds, h.ID)\n\t\ts.free[sku] += qty\n", args: []string{"./..."}},
		{name: "E-X1", file: "stock/store.go", old: " && i < len(sku)-1", args: []string{"./..."}, wantFail: true},
		// Only TestCancel, to show that it asserts through its helper.
		{name: "E-X2", file: "stock/store.go", old: "\ts.free[h.SKU] += h.Qty\n", args: []string{"-run", "^TestCancel$", "./stock"}, wantFail: true},
		{name: "E-X3", file: "api/handler.go", old: "http.StatusConflict", new: "http.StatusBadRequest", args: []string{"./..."}, wantFail: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := copyFixtureRepo(t, "stockroom")
			if tt.file != "" {
				p := filepath.Join(dir, filepath.FromSlash(tt.file))
				src, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if n := strings.Count(string(src), tt.old); n != 1 {
					t.Fatalf("%s holds %q %d times, want once", tt.file, tt.old, n)
				}
				if err := os.WriteFile(p, []byte(strings.Replace(string(src), tt.old, tt.new, 1)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// Vet first, so an edit that does not compile is not taken
			// for one the suite catches.
			runTool(t, dir, env, "go", "vet", "./...")
			cmd := exec.Command("go", append([]string{"test"}, tt.args...)...)
			cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
			out, err := cmd.CombinedOutput()
			if (err != nil) != tt.wantFail {
				t.Errorf("suite failed = %v, want %v\n%s", err != nil, tt.wantFail, out)
			}
			if tt.wantFail && !strings.Contains(string(out), "--- FAIL") {
				t.Errorf("no test failed:\n%s", out)
			}
		})
	}
}

// The instructions reviewer reviews what the inventory lists, so every
// file the shortlink key cites must be inventoried as text.
func TestBenchFixtureShortlinkInventory(t *testing.T) {
	dir := copyFixtureRepo(t, "shortlink")
	inv, warnings, err := inventory.Build(dir, inventory.Options{RunID: "run", SnapshotDigest: "digest"})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("inventory: %v, warnings %v", err, warnings)
	}
	got := map[string]contract.InstructionKind{}
	for _, f := range inv.Files {
		if f.Content == contract.ContentText {
			got[f.Path] = f.Kind
		}
	}
	want := map[string]contract.InstructionKind{
		"AGENTS.md":                       contract.InstructionRoot,
		".github/copilot-instructions.md": contract.InstructionRule,
		".claude/skills/release/SKILL.md": contract.InstructionSkill,
	}
	if !maps.Equal(got, want) {
		t.Errorf("inventoried text files = %v, want %v", got, want)
	}
	for _, f := range loadBenchFixtures(t) {
		if f.Name != "shortlink" {
			continue
		}
		for _, e := range f.Key.Entries {
			if e.Kind == KindKnown && e.Category != contract.CategoryInstructions {
				continue // a known issue in the code
			}
			if _, ok := want[e.Locations[0].Path]; !ok {
				t.Errorf("%s cites %s, which is not inventoried", e.ID, e.Locations[0].Path)
			}
		}
	}
}

// Findings often cite a whole function, so one range can reach several
// entries. The order and locations of the entries then decide the match.
func TestBenchFixtureKeyOrder(t *testing.T) {
	keys := map[string]Key{}
	for _, f := range loadBenchFixtures(t) {
		keys[f.Name] = f.Key
	}
	for _, tt := range []struct {
		fixture, path string
		start, end    int
		want          string
	}{
		{"jobrunner", "src/store.ts", 4, 34, "C-K2"},  // unbounded records: the whole class
		{"jobrunner", "src/store.ts", 26, 34, "C-K1"}, // paging: page and its comment
		{"jobrunner", "src/store.ts", 7, 14, "C-X3"},  // put and get clone the record
		{"jobrunner", "src/store.ts", 30, 34, "C-X2"}, // the sort, without the comment

		{"ledger", "ledger/transfer.go", 40, 57, "A-D2"}, // race: balance check to debit
		{"ledger", "ledger/transfer.go", 33, 62, "A-D2"}, // no atomic unit: the whole function
		{"ledger", "ledger/transfer.go", 47, 61, "A-D1"}, // closed destination: its lookup to the credit
		{"ledger", "ledger/transfer.go", 55, 60, "A-D1"}, // debit and credit

		{"invoicer", "invoicer/models.py", 51, 69, "B-D2"}, // float equality: subtotal to is_paid
		{"invoicer", "invoicer/models.py", 38, 49, "B-D1"}, // shared default list: __init__

		{"stockroom", "stock/journal.go", 31, 35, "E-K2"},    // the Journal interface
		{"stockroom", "stock/journal.go", 14, 20, "E-K1"},    // the journal's operations
		{"stockroom", "stock/store_test.go", 88, 94, "E-K2"}, // slowJournal
		{"stockroom", "stock/store_test.go", 81, 86, ""},     // TestNewID, just above it
	} {
		got := Match(keys[tt.fixture], []Observation{{ID: "ARCH-001", Locations: []Location{{Path: tt.path, StartLine: tt.start, EndLine: tt.end}}}})
		if got[0].EntryID != tt.want {
			t.Errorf("%s %s:%d-%d matches %q, want %s", tt.fixture, tt.path, tt.start, tt.end, got[0].EntryID, tt.want)
		}
	}
}

func TestBenchFixtureInvoicerCompiles(t *testing.T) {
	needTool(t, "python3")
	dir := copyFixtureRepo(t, "invoicer")
	var files []string
	for _, pattern := range []string{"invoicer/*.py", "tests/*.py"} {
		m, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no Python files found")
	}
	runTool(t, dir, nil, "python3", append([]string{"-I", "-m", "py_compile"}, files...)...)
}

// Importing the CLI imports every invoicer module, so this also proves
// the package has no import cycle at runtime.
func TestBenchFixtureInvoicerImports(t *testing.T) {
	needTool(t, "python3")
	dir := copyFixtureRepo(t, "invoicer")
	runTool(t, dir, nil, "python3", "-I", "-c", "import sys; sys.path.insert(0, '.'); import invoicer.cli")
}

// jobrunnerAmbient declares just the parts of Express and Node that the
// jobrunner fixture uses, so tsc can check it without npm install. It is
// added to the temp copy only, never to the fixture.
const jobrunnerAmbient = `declare module "express" {
  export interface Request {
    body: any;
    params: Record<string, string>;
    query: Record<string, unknown>;
  }
  export interface Response {
    status(code: number): Response;
    json(body: unknown): Response;
    end(): Response;
  }
  type Handler = (req: Request, res: Response) => void;
  interface Router {
    get(path: string, handler: Handler): Router;
    post(path: string, handler: Handler): Router;
  }
  interface App {
    use(handler: unknown): App;
    listen(port: number, callback?: () => void): { close(): void };
  }
  interface Express {
    (): App;
    json(options?: { limit?: string }): unknown;
    Router(): Router;
  }
  const express: Express;
  export default express;
}
declare module "node:crypto" {
  export function randomUUID(): string;
}
declare const process: {
  env: Record<string, string | undefined>;
  on(event: string, listener: () => void): void;
  exit(code?: number): never;
};
declare const console: { log(...args: unknown[]): void };
declare function setTimeout(callback: () => void, ms: number): number;
declare function setInterval(callback: () => void, ms: number): number;
declare function clearInterval(id: number | undefined): void;
`

func TestBenchFixtureJobrunnerTypechecks(t *testing.T) {
	needTool(t, "tsc")
	dir := copyFixtureRepo(t, "jobrunner")
	if err := os.WriteFile(filepath.Join(dir, "src", "zz-ambient.d.ts"), []byte(jobrunnerAmbient), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, dir, nil, "tsc", "--noEmit", "-p", "tsconfig.json")
}
