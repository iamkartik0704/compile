package wailsapp

import (
	"context"
	"os"
	"strings"
	"testing"

	"compile-sidecar/internal/cirepro"
)

func TestCIReplayRejectsStaleAttachment(t *testing.T) {
	service := NewCIReplayService(func() string { return "new-workspace" }, nil)
	service.id, service.root, service.session = "attached", "old-workspace", &cirepro.Session{}
	if _, err := service.Investigate(context.Background(), "attached", "", "", false); err == nil {
		t.Fatal("a replay attached in a different workspace was accepted")
	}
}

func TestCIReplayAgentEvidence(t *testing.T) {
	bundle := os.Getenv("COMPILE_DESKTOP_TEST_BUNDLE")
	if bundle == "" {
		t.Skip("configure a real fixture bundle to exercise the desktop backend")
	}
	repo := os.Getenv("COMPILE_DESKTOP_TEST_REPO")
	session, err := cirepro.OpenSession(repo, bundle)
	if err != nil {
		t.Fatal(err)
	}
	service := NewCIReplayService(func() string { return repo }, nil)
	service.id, service.root, service.session = "attached", repo, session
	evidence, err := service.Investigate(context.Background(), "attached", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.Replay.Status != "reproduced" || evidence.Replay.Commit != evidence.Report.Commit ||
		evidence.Replay.Detail != "" || evidence.Report.Failures[0].Detail != "" {
		t.Fatalf("unexpected default evidence: %#v", evidence)
	}
	evidence, err = service.Investigate(context.Background(), "attached", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(evidence.Replay.Detail, "Expected 8, got 7") {
		t.Fatalf("missing captured failure detail: %#v", evidence)
	}
}
