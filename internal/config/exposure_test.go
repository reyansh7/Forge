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
	var worldOpen []int
	var sshRestricted bool
	for _, m := range block.FindAllStringSubmatch(strings.ReplaceAll(string(raw), "\r\n", "\n"), -1) {
		body := m[1]
		p := port.FindStringSubmatch(body)
		if p == nil {
			t.Fatalf("an ingress rule has no tcp port, so it is not limited to one: %s", body)
		}
		n, _ := strconv.Atoi(p[1])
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
