package runtime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Docker labels Forge sets on every workload it starts (7.17).
//
// A label is how the usage sampler finds Forge containers with one
// `docker ps` call. It is a hint, never proof: an image can declare
// LABEL forge.deployment=... and every container made from it inherits
// that. Forge's run-time --label overrides the image label for
// containers it starts, but the sampler still cross-checks every
// labelled id against the deployment row before storing anything.
const (
	LabelManaged    = "forge.managed"
	LabelDeployment = "forge.deployment"
	LabelNode       = "forge.node"
)

// Identity says which deployment and node a container belongs to. It
// rides on Resources because the Limited run paths already receive that
// value; a new parameter would make fakes with the old method signature
// silently stop satisfying the type assertions in the deploy saga.
// The zero value means "no labels" (tests and legacy callers).
type Identity struct {
	DeploymentID string
	NodeID       string
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// containerIDPattern matches a Docker container id, short (12) or full (64).
var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// labelFlags is the argv for the labels. Both ids are validated as UUIDs
// so neither can carry a flag or a newline into the docker command line.
func labelFlags(id Identity) ([]string, error) {
	if id == (Identity{}) {
		return nil, nil
	}
	if !uuidPattern.MatchString(id.DeploymentID) || !uuidPattern.MatchString(id.NodeID) {
		return nil, fmt.Errorf("invalid container identity")
	}
	return []string{
		"--label", LabelManaged + "=1",
		"--label", LabelDeployment + "=" + id.DeploymentID,
		"--label", LabelNode + "=" + id.NodeID,
	}, nil
}

// LabelledContainer is a running container that claims to be a Forge
// workload. The claim is unverified; see the label constants.
type LabelledContainer struct {
	ID           string // full 64-hex container id
	DeploymentID string
	NodeID       string
}

// ContainerUsage is one `docker stats` reading.
type ContainerUsage struct {
	ID            string // full container id
	CPUMillis     int    // thousandths of one core: docker's percent * 10
	MemUsedBytes  int64
	MemLimitBytes int64
	Pids          int
}

// ListLabelled returns running containers that carry the forge.managed
// label. Rows whose ids or label values are malformed are dropped here,
// so a hostile image label cannot reach later code as a weird string.
func (HostDocker) ListLabelled(ctx context.Context) ([]LabelledContainer, error) {
	cmd := exec.CommandContext(ctx, "docker", "ps", "--no-trunc",
		"--filter", "label="+LabelManaged+"=1",
		"--format", `{{.ID}}|{{.Label "`+LabelDeployment+`"}}|{{.Label "`+LabelNode+`"}}`)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w", err)
	}
	return parseLabelled(out), nil
}

func parseLabelled(out []byte) []LabelledContainer {
	var res []LabelledContainer
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		parts := strings.Split(strings.TrimSpace(sc.Text()), "|")
		if len(parts) != 3 {
			continue
		}
		id, dep, node := parts[0], parts[1], parts[2]
		if !containerIDPattern.MatchString(id) || !uuidPattern.MatchString(dep) || !uuidPattern.MatchString(node) {
			continue
		}
		res = append(res, LabelledContainer{ID: id, DeploymentID: dep, NodeID: node})
	}
	return res
}

// Stats reads CPU, memory and process count for the given container ids
// in one `docker stats --no-stream` call.
//
// If any id no longer exists, Docker exits 1 and prints nothing for the
// others (verified, docker 29.6.1). That error is returned and the
// caller skips the tick; the next one is seconds away.
func (HostDocker) Stats(ctx context.Context, ids []string) ([]ContainerUsage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []string{"stats", "--no-stream", "--format", "{{json .}}", "--"}
	for _, id := range ids {
		if !containerIDPattern.MatchString(id) {
			return nil, fmt.Errorf("invalid container id")
		}
		args = append(args, id)
	}
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker stats: %w", err)
	}
	res, _, err := parseStats(out)
	return res, err
}

// parseStats turns `docker stats --format '{{json .}}'` lines into
// readings. A row it cannot trust is skipped and counted, never
// guessed at: a placeholder like "--" must not become a zero reading.
func parseStats(out []byte) ([]ContainerUsage, int, error) {
	var res []ContainerUsage
	skipped := 0
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var row struct {
			Container string `json:"Container"`
			CPUPerc   string `json:"CPUPerc"`
			MemUsage  string `json:"MemUsage"`
			PIDs      string `json:"PIDs"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			skipped++
			continue
		}
		cpu, ok1 := parsePercent(row.CPUPerc)
		used, limit, ok2 := parseMemUsage(row.MemUsage)
		pids, err := strconv.Atoi(strings.TrimSpace(row.PIDs))
		if !ok1 || !ok2 || err != nil || pids < 0 || !containerIDPattern.MatchString(row.Container) {
			skipped++
			continue
		}
		res = append(res, ContainerUsage{ID: row.Container, CPUMillis: cpu, MemUsedBytes: used, MemLimitBytes: limit, Pids: pids})
	}
	return res, skipped, sc.Err()
}

// parsePercent converts "198.41%" to 1984. Docker reports 100% for one
// core, so percent*10 is thousandths of a core.
func parsePercent(s string) (int, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 100000 {
		return 0, false
	}
	return int(math.Round(f * 10)), true
}

var byteUnits = map[string]float64{
	"B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
	"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40,
}

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([A-Za-z]+)$`)

// parseMemUsage converts "436KiB / 7.401GiB" to bytes.
func parseMemUsage(s string) (used, limit int64, ok bool) {
	a, b, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, false
	}
	used, ok1 := parseSize(a)
	limit, ok2 := parseSize(b)
	return used, limit, ok1 && ok2
}

func parseSize(s string) (int64, bool) {
	m := sizePattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	unit, known := byteUnits[m[2]]
	f, err := strconv.ParseFloat(m[1], 64)
	if !known || err != nil {
		return 0, false
	}
	v := f * unit
	if v > math.MaxInt64/2 {
		return 0, false
	}
	return int64(math.Round(v)), true
}
