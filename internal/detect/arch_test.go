package detect

import (
	"strings"
	"testing"
)

func TestDockerfilePlatformError(t *testing.T) {
	amd := []byte("FROM --platform=linux/amd64 node:24-alpine\nEXPOSE 3000\n")
	if err := DockerfilePlatformError(amd, "arm64"); err == nil || !strings.Contains(err.Error(), "unsupported_arch") {
		t.Fatalf("amd64 pin on arm64: %v", err)
	}
	if err := DockerfilePlatformError(amd, "amd64"); err != nil {
		t.Fatal(err)
	}
	plain := []byte("FROM node:24-alpine\n")
	if err := DockerfilePlatformError(plain, "arm64"); err != nil {
		t.Fatal(err)
	}
	tag := []byte("FROM python:3.12-alpine-amd64\n")
	if err := DockerfilePlatformError(tag, "aarch64"); err == nil {
		t.Fatal("expected the amd64 tag to be rejected on arm64")
	}
}
