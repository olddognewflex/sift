package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func validInventory() InstructionInventory {
	return InstructionInventory{
		Header:         NewHeader(KindInstructionInventory, "run-1"),
		SnapshotDigest: "sha256:abc",
		TokenEstimator: "ceil(bytes / 4)",
		MaxFileBytes:   100,
		Files: []InstructionFile{
			{Path: "AGENTS.md", Kind: InstructionRoot, Pattern: "AGENTS.md", AutoLoaded: true, Content: ContentText, Bytes: 8, Lines: 2, ApproxTokens: 2},
			{Path: "docs/arch.md", Kind: InstructionDomainDoc, Pattern: "docs/**/*.md", Content: ContentOversized, Bytes: 101},
			{Path: "x/CLAUDE.md", Kind: InstructionNested, Pattern: "**/CLAUDE.md", AutoLoaded: true, Content: ContentBinary, Bytes: 4, LinkTarget: "AGENTS.md"},
		},
		Totals: []InstructionTotal{
			{Kind: InstructionRoot, Files: 1, Bytes: 8, Lines: 2, ApproxTokens: 2},
			{Kind: InstructionNested, Files: 1, Bytes: 4},
			{Kind: InstructionSkill},
			{Kind: InstructionRule},
			{Kind: InstructionDomainDoc, Files: 1, Bytes: 101},
		},
		Skipped: []InventorySkip{{Path: ".claude/skills", Reason: SkipSymlinkOutside}, {Path: "CLAUDE.md", Reason: SkipSymlinkBroken}},
	}
}

func TestInventoryRoundTrip(t *testing.T) {
	inv := validInventory()
	data, err := json.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	var back InstructionInventory
	if err := Decode(data, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Files) != 3 || back.Files[2].LinkTarget != "AGENTS.md" {
		t.Errorf("round trip = %+v", back)
	}
	unknown := strings.Replace(string(data), `"max_file_bytes"`, `"extra":1,"max_file_bytes"`, 1)
	if err := Decode([]byte(unknown), &back); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestInventoryEmptyIsValid(t *testing.T) {
	inv := validInventory()
	inv.Files, inv.Skipped = []InstructionFile{}, []InventorySkip{}
	for i := range inv.Totals {
		inv.Totals[i] = InstructionTotal{Kind: inv.Totals[i].Kind}
	}
	if err := inv.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestInventoryValidation(t *testing.T) {
	cases := map[string]struct {
		mutate func(*InstructionInventory)
		want   string
	}{
		"wrong kind":          {func(i *InstructionInventory) { i.Kind = KindFindings }, "kind"},
		"no digest":           {func(i *InstructionInventory) { i.SnapshotDigest = "" }, "snapshot_digest"},
		"no estimator":        {func(i *InstructionInventory) { i.TokenEstimator = "" }, "token_estimator"},
		"no limit":            {func(i *InstructionInventory) { i.MaxFileBytes = 0 }, "max_file_bytes"},
		"unsorted files":      {func(i *InstructionInventory) { i.Files[0], i.Files[1] = i.Files[1], i.Files[0] }, "not sorted"},
		"duplicate file":      {func(i *InstructionInventory) { i.Files[1].Path = "AGENTS.md" }, "duplicate"},
		"absolute path":       {func(i *InstructionInventory) { i.Files[0].Path = "/etc/AGENTS.md" }, "files[0].path"},
		"escaping link":       {func(i *InstructionInventory) { i.Files[2].LinkTarget = "../secret" }, "link_target"},
		"bad kind":            {func(i *InstructionInventory) { i.Files[0].Kind = "memo" }, "files[0].kind"},
		"bad content":         {func(i *InstructionInventory) { i.Files[0].Content = "image" }, "files[0].content"},
		"no pattern":          {func(i *InstructionInventory) { i.Files[0].Pattern = "" }, "pattern"},
		"auto_loaded wrong":   {func(i *InstructionInventory) { i.Files[1].AutoLoaded = true }, "auto_loaded"},
		"binary counted":      {func(i *InstructionInventory) { i.Files[2].Lines = 1 }, "no line or token count"},
		"oversized too small": {func(i *InstructionInventory) { i.Files[1].Bytes = 100 }, "does not exceed"},
		"text too big":        {func(i *InstructionInventory) { i.Files[0].Bytes = 101; i.Totals[0].Bytes = 101 }, "files[0].bytes: 101 exceeds max_file_bytes"},
		"negative":            {func(i *InstructionInventory) { i.Files[0].Bytes = -1 }, "negative"},
		"totals missing kind": {func(i *InstructionInventory) { i.Totals = i.Totals[:4] }, "one per kind"},
		"totals out of order": {func(i *InstructionInventory) { i.Totals[0], i.Totals[1] = i.Totals[1], i.Totals[0] }, "totals[0]"},
		"totals wrong sum":    {func(i *InstructionInventory) { i.Totals[0].Lines = 3 }, "totals[0]"},
		"bad skip reason":     {func(i *InstructionInventory) { i.Skipped[0].Reason = "other" }, "reason"},
		"unsorted skipped":    {func(i *InstructionInventory) { i.Skipped[0], i.Skipped[1] = i.Skipped[1], i.Skipped[0] }, "skipped[1].path"},
		"duplicate skipped":   {func(i *InstructionInventory) { i.Skipped[1].Path = i.Skipped[0].Path }, "duplicate"},
	}
	for name, c := range cases {
		inv := validInventory()
		c.mutate(&inv)
		err := inv.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, c.want)
		}
	}
}
