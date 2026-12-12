package runtime

import (
	"context"
	"slices"
	"strings"
	"testing"
)

const (
	depID  = "0b1c7e0e-5d58-4b8e-9d3a-6f1f3f0a1111"
	nodeID = "9a8b7c6d-1111-4222-8333-444455556666"
)

func TestRunArgsCarryForgeLabels(t *testing.T) {
	args, err := dockerRunArgs("forgeimg", "forge-run-abc", "127.0.0.1:9:8080", nil, 8080, nil, "", "",
		Resources{Identity: Identity{DeploymentID: depID, NodeID: nodeID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"forge.managed=1", "forge.deployment=" + depID, "forge.node=" + nodeID} {
		i := slices.Index(args, want)
		if i < 1 || args[i-1] != "--label" {
			t.Fatalf("missing --label %s in %v", want, args)
		}
	}
	// The labels must come before the image: anything after "--" is the
	// image and its command.
	if slices.Index(args, "--label") > slices.Index(args, "--") {
		t.Fatalf("labels placed after the image separator: %v", args)
	}
}

func TestRunArgsWithoutIdentityHaveNoLabels(t *testing.T) {
	args, err := dockerRunArgs("forgeimg", "forge-run-abc", "127.0.0.1:9:8080", nil, 8080, nil, "", "", Resources{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "--label") {
		t.Fatalf("unexpected label with a zero Identity: %v", args)
	}
}

func TestRunArgsRefuseMalformedIdentity(t *testing.T) {
	for _, id := range []Identity{
		{DeploymentID: "not-a-uuid", NodeID: nodeID},
		{DeploymentID: depID, NodeID: "x y"},
		{DeploymentID: depID},
		{NodeID: nodeID},
		{DeploymentID: depID + "\n--privileged", NodeID: nodeID},
	} {
		if _, err := dockerRunArgs("forgeimg", "c", "127.0.0.1:9:8080", nil, 8080, nil, "", "", Resources{Identity: id}); err == nil {
			t.Errorf("identity %+v was accepted", id)
		}
	}
}

func TestIdentityIsNotACustomBudget(t *testing.T) {
	if (Resources{Identity: Identity{DeploymentID: depID, NodeID: nodeID}}).Custom() {
		t.Fatal("an Identity must not make a runner without limit support refuse the deploy")
	}
}

func TestParseStats(t *testing.T) {
	const full = "5be2fa02e0eee23b08517012696460216a45dad7f524decddee59cc742a963db"
	in := `{"Container":"` + full + `","CPUPerc":"50.14%","MemUsage":"436KiB / 7.401GiB","PIDs":"1"}
{"Container":"141bbb0151c2e9955683c95d76204c849fda0f4764f2a297c5b5097c48118450","CPUPerc":"198.41%","MemUsage":"576KiB / 256MiB","PIDs":"2"}
`
	got, skipped, err := parseStats([]byte(in))
	if err != nil || skipped != 0 || len(got) != 2 {
		t.Fatalf("got %v skipped %d err %v", got, skipped, err)
	}
	if got[0].ID != full || got[0].CPUMillis != 501 || got[0].MemUsedBytes != 446464 || got[0].Pids != 1 {
		t.Fatalf("first row %+v", got[0])
	}
	// 100% is one core (verified against docker 29.6.1), so 198.41% is 1984 millicores.
	if got[1].CPUMillis != 1984 || got[1].MemLimitBytes != 256<<20 {
		t.Fatalf("second row %+v", got[1])
	}
	// 7.401 GiB is a little over 7 GiB and under 8 GiB.
	if got[0].MemLimitBytes <= 7<<30 || got[0].MemLimitBytes >= 8<<30 {
		t.Fatalf("limit %d", got[0].MemLimitBytes)
	}
}

func TestParseStatsUnitsAndPlaceholders(t *testing.T) {
	id := strings.Repeat("a", 64)
	cases := []struct {
		name, cpu, mem, pids string
		ok                   bool
		used                 int64
	}{
		{"zero", "0.00%", "0B / 0B", "0", true, 0},
		{"si kB", "1.00%", "1kB / 1GB", "3", true, 1000},
		{"iec MiB", "1.00%", "1.5MiB / 2GiB", "3", true, 1572864},
		{"placeholder cpu", "--", "1MiB / 2MiB", "1", false, 0},
		{"placeholder mem", "1%", "-- / --", "1", false, 0},
		{"garbage unit", "1%", "1QB / 2MiB", "1", false, 0},
		{"negative", "-1%", "1MiB / 2MiB", "1", false, 0},
		{"bad pids", "1%", "1MiB / 2MiB", "--", false, 0},
	}
	for _, c := range cases {
		line := `{"Container":"` + id + `","CPUPerc":"` + c.cpu + `","MemUsage":"` + c.mem + `","PIDs":"` + c.pids + `"}`
		got, skipped, err := parseStats([]byte(line))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.ok && (len(got) != 1 || got[0].MemUsedBytes != c.used) {
			t.Errorf("%s: got %+v skipped %d", c.name, got, skipped)
		}
		if !c.ok && (len(got) != 0 || skipped != 1) {
			t.Errorf("%s: a bad row was kept: %+v skipped %d", c.name, got, skipped)
		}
	}
}

func TestParseStatsEmptyAndMalformed(t *testing.T) {
	if got, _, err := parseStats(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	if got, skipped, _ := parseStats([]byte("not json\n")); len(got) != 0 || skipped != 1 {
		t.Fatalf("malformed line must be skipped, got %v skipped %d", got, skipped)
	}
}

func TestParseLabelled(t *testing.T) {
	good := strings.Repeat("c", 64)
	in := good + "|" + depID + "|" + nodeID + "\n" +
		strings.Repeat("d", 64) + "|" + "not-a-uuid" + "|" + nodeID + "\n" + // spoofed or hand-made label value
		strings.Repeat("e", 64) + "||\n" + // matched forge.managed only
		"zz" + "|" + depID + "|" + nodeID + "\n" + // not a container id
		"\n"
	got := parseLabelled([]byte(in))
	if len(got) != 1 || got[0].ID != good || got[0].DeploymentID != depID || got[0].NodeID != nodeID {
		t.Fatalf("got %+v", got)
	}
}

func TestStatsRejectsNonHexIDBeforeRunningDocker(t *testing.T) {
	for _, id := range []string{"", "--all", "abc def", "../x", "my-container", strings.Repeat("a", 65)} {
		if _, err := (HostDocker{}).Stats(context.Background(), []string{id}); err == nil {
			t.Errorf("id %q was accepted", id)
		}
	}
}
