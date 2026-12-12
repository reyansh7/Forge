package detect

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RejectForeignPlatform fails a recipe that pins a CPU architecture
// other than this process. Generated Forge Dockerfiles use multi-arch
// official tags and do not pin. A user Dockerfile with
// --platform=linux/amd64 builds an image an Ampere worker cannot run.
func RejectForeignPlatform(dir string) error {
	body, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return nil
	}
	return DockerfilePlatformError(body, runtime.GOARCH)
}

// DockerfilePlatformError reports a FROM line that requests a different
// architecture than hostArch. hostArch uses Go names: arm64 or amd64.
// A FROM without a platform pin is not an error; the daemon pulls the
// manifest for its own architecture, and a missing variant fails the pull.
func DockerfilePlatformError(body []byte, hostArch string) error {
	host := normalizeArch(hostArch)
	if host == "" {
		return nil
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(strings.ToUpper(line), "FROM ") {
			continue
		}
		pinned := pinnedArch(line)
		if pinned != "" && pinned != host {
			return fmt.Errorf("unsupported_arch: Dockerfile pins linux/%s but this host is linux/%s. Remove the platform pin or use a base image that publishes linux/%s", pinned, host, host)
		}
	}
	return nil
}

func normalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "arm64", "aarch64":
		return "arm64"
	case "amd64", "x86_64":
		return "amd64"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

func pinnedArch(line string) string {
	low := strings.ToLower(line)
	switch {
	case strings.Contains(low, "--platform=linux/amd64"), strings.Contains(low, "--platform=amd64"):
		return "amd64"
	case strings.Contains(low, "--platform=linux/arm64"), strings.Contains(low, "--platform=arm64"), strings.Contains(low, "--platform=linux/aarch64"):
		return "arm64"
	}
	fields := strings.Fields(line)
	var image string
	for _, field := range fields {
		lowField := strings.ToLower(field)
		if lowField == "from" || lowField == "as" || strings.HasPrefix(lowField, "--") {
			if lowField == "as" {
				break
			}
			continue
		}
		image = lowField
		break
	}
	switch {
	case strings.Contains(image, "amd64"):
		return "amd64"
	case strings.Contains(image, "arm64"), strings.Contains(image, "aarch64"):
		return "arm64"
	default:
		return ""
	}
}
