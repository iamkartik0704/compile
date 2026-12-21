package cirepro

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAgentToolsRespectBundleScope(t *testing.T) {
	server := newAgentServer(&Session{repo: t.TempDir(), metadata: testManifest()}, "", false)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "compile-ci-repro-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 2 || tools.Tools[0].Name != "inspect_ci_replay" || tools.Tools[1].Name != "replay_failed_test" {
		t.Fatalf("unexpected tools: %#v", tools.Tools)
	}
	expected := testManifest()
	result := callAgentTool[Inspection](t, ctx, session, "inspect_ci_replay", testSelection{
		Test: expected.Failures[0].Name,
	})
	if result.Commit != expected.Commit || result.Runner != "ctest" ||
		len(result.Failures) != 1 || result.Failures[0].Detail != "" {
		t.Fatalf("unexpected inspection: %#v", result)
	}
	rejected, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "replay_failed_test", Arguments: testSelection{Test: "unrecorded-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rejected.IsError || len(rejected.Content) != 1 {
		t.Fatalf("unexpected rejection: %#v", rejected)
	}
	message, ok := rejected.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(message.Text, "listed in the bundle") {
		t.Fatalf("unexpected rejection content: %#v", rejected.Content)
	}
}

func TestAgentReplayProcess(t *testing.T) {
	binary := os.Getenv("COMPILE_MCP_TEST_BINARY")
	if binary == "" {
		t.Skip("set COMPILE_MCP_TEST_BINARY, COMPILE_MCP_TEST_REPO and COMPILE_MCP_TEST_BUNDLE for the Docker smoke test")
	}
	bundle, repo := os.Getenv("COMPILE_MCP_TEST_BUNDLE"), os.Getenv("COMPILE_MCP_TEST_REPO")
	metadata, err := readManifest(bundle)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "compile-ci-repro-smoke", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{
		Command: exec.Command(binary, "mcp", "--repo", repo, "--bundle", bundle, "--include-output"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	selected := metadata.Failures[0].Name
	list := callAgentTool[Inspection](t, ctx, session, "inspect_ci_replay", testSelection{})
	if list.Runner != metadata.Config.runnerName() || list.Commit != metadata.Commit ||
		len(list.Failures) != 1 || list.Failures[0].Name != selected || list.Failures[0].Detail != "" {
		t.Fatalf("unexpected bundle summary: %#v", list)
	}
	detail := callAgentTool[Inspection](t, ctx, session, "inspect_ci_replay", testSelection{Test: selected})
	if len(detail.Failures) != 1 || !strings.Contains(detail.Failures[0].Detail, "Expected 8, got 7") {
		t.Fatalf("unexpected captured diagnostics: %#v", detail)
	}
	outcome := callAgentTool[ReplayOutcome](t, ctx, session, "replay_failed_test", testSelection{Test: selected})
	if outcome.Status != "reproduced" || outcome.Commit != metadata.Commit || outcome.Test != selected ||
		!strings.Contains(outcome.Detail, "Expected 8, got 7") {
		t.Fatalf("unexpected replay outcome: %#v", outcome)
	}
}

func callAgentTool[T any](t *testing.T, ctx context.Context, session *mcp.ClientSession, tool string, args testSelection) T {
	t.Helper()
	var decoded T
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("%s failed: %+v", tool, result.Content)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}
