package config

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Postgres, Redis and the Caddy admin API must never be reachable from outside
// the machine. These tests read the shipped files, so a careless edit that
// publishes a port to the world fails here before it reaches a VM.

func TestComposePublishesNoPortBeyondLoopback(t *testing.T) {
	raw, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	inPorts := false
	found := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case trim == "ports:":
			inPorts = true
		case inPorts && strings.HasPrefix(trim, "- "):
			found++
			mapping := strings.Trim(strings.TrimPrefix(trim, "- "), `"' `)
			if !strings.HasPrefix(mapping, "127.0.0.1:") {
				t.Errorf("compose publishes %q on every interface; bind it to 127.0.0.1", mapping)
			}
		case trim != "" && !strings.HasPrefix(trim, "#"):
			inPorts = false
		}
	}
	if found < 5 {
		t.Fatalf("found %d published ports, expected postgres, redis and caddy's; the parser is broken", found)
	}
}

func TestOracleSecurityListOpensOnlyWebPortsToTheWorld(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/oci/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)ingress_security_rules\s*\{(.*?)\n  \}`)
	port := regexp.MustCompile(`min\s*=\s*(\d+)`)
	upper := regexp.MustCompile(`max\s*=\s*(\d+)`)
	var worldOpen []int
	var sshRestricted bool
	for _, m := range block.FindAllStringSubmatch(strings.ReplaceAll(string(raw), "\r\n", "\n"), -1) {
		body := m[1]
		p := port.FindStringSubmatch(body)
		if p == nil {
			t.Fatalf("an ingress rule has no tcp port, so it is not limited to one: %s", body)
		}
		n, _ := strconv.Atoi(p[1])
		if u := upper.FindStringSubmatch(body); u == nil || u[1] != p[1] {
			t.Errorf("an ingress rule opens a port range, not the single port %d: %s", n, body)
		}
		if strings.Contains(body, `"0.0.0.0/0"`) {
			worldOpen = append(worldOpen, n)
		} else if n == 22 && strings.Contains(body, "var.ssh_cidr") {
			sshRestricted = true
		}
	}
	for _, n := range worldOpen {
		if n != 80 && n != 443 {
			t.Errorf("port %d is open to the whole internet; only 80 and 443 may be", n)
		}
	}
	if len(worldOpen) != 2 {
		t.Errorf("world-open ports = %v, want exactly 80 and 443", worldOpen)
	}
	if !sshRestricted {
		t.Error("SSH must be limited to var.ssh_cidr, not the world")
	}
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// Oracle warns that editing its Ubuntu images' firewall with UFW can leave the
// instance unable to boot, so neither first boot nor the installer may use it.
func TestOraclePackageDoesNotUseUFW(t *testing.T) {
	ufw := regexp.MustCompile(`(?m)^[^#\n]*\bufw\b`)
	for _, p := range []string{"deploy/oci/cloud-init.yaml", "deploy/oci/install-forge.sh"} {
		if line := ufw.FindString(readRepoFile(t, p)); line != "" {
			t.Errorf("%s still runs ufw: %q", p, line)
		}
	}
}

// Ubuntu's golang-go package is older than go.mod requires, so the installer
// pins the official toolchain. The pin must move with go.mod.
func TestOracleInstallerPinsTheModuleToolchain(t *testing.T) {
	want := regexp.MustCompile(`(?m)^toolchain go(\S+)$`).FindStringSubmatch(readRepoFile(t, "go.mod"))
	if want == nil {
		t.Fatal("go.mod has no toolchain line")
	}
	script := readRepoFile(t, "deploy/oci/install-forge.sh")
	if !strings.Contains(script, "\nGO_VERSION="+want[1]+"\n") {
		t.Errorf("install-forge.sh must set GO_VERSION=%s", want[1])
	}
	if !regexp.MustCompile(`(?m)^GO_SHA256=[0-9a-f]{64}$`).MatchString(script) {
		t.Error("install-forge.sh must pin the tarball's sha256")
	}
	if strings.Contains(script, "golang-go") {
		t.Error("install-forge.sh still installs the distro Go")
	}
}

// A host-installed Caddy cannot resolve host.docker.internal, and the API's
// relative data-key path resolves under / for a systemd unit.
func TestOracleInstallerRequiresHostSettings(t *testing.T) {
	script := readRepoFile(t, "deploy/oci/install-forge.sh")
	for _, line := range []string{
		"require_value FORGE_CADDY_UPSTREAM_HOST 127.0.0.1",
		"require_value FORGE_DASHBOARD_UPSTREAM 127.0.0.1:3000",
		"require_value FORGE_DATA_KEY_FILE /var/lib/forge/data.key",
	} {
		if !strings.Contains(script, line) {
			t.Errorf("install-forge.sh must run %q", line)
		}
	}
}

// The memory budget reserves room for one build. The worker default is four.
func TestOracleWorkerRunsOneBuildAtATime(t *testing.T) {
	if !strings.Contains(readRepoFile(t, "deploy/oci/forge-worker.service"), "\nEnvironment=FORGE_MAX_INFLIGHT_PER_NODE=1\n") {
		t.Error("forge-worker.service must limit the worker to one job at a time")
	}
}
