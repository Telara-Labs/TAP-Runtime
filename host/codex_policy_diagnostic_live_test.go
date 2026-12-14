package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveCodexNeverPolicyReportsRefusalWithoutAForm(t *testing.T) {
	requireLiveClientTests(t)
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex is not installed")
	}
	store := interpreterStore(t)
	bin := filepath.Join(t.TempDir(), "host")
	build := exec.Command("go", "build", "-ldflags", testRunnerLinkFlags(t), "-o", bin, "./host")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the runner: %v\n%s", err, out)
	}
	pkg := writePackage(t, writeManifest, "echo fixture > out/live.txt && echo written || echo refused\n")
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(work, "catalog")
	identity := stageLivePackage(t, catalog, pkg)
	digest, _ := identity["digest"].(string)
	config := filepath.Join(work, "config")
	fixtureTrust := &trustStore{path: filepath.Join(config, "tap", "trusted.json")}
	if err := fixtureTrust.add(digest, "writer", pkg); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{"serve", "--interpreters", store, "--runs", filepath.Join(work, "runs"), "--config-dir", config, "--catalog-root", catalog})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", "-c", fmt.Sprintf("mcp_servers.tap.command=%q", bin), "-c", "mcp_servers.tap.args="+string(args), "app-server")
	cmd.Dir = work
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cmd.Process.Kill(); cmd.Wait() }()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	send := func(v any) {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := in.Write(append(b, '\n')); e != nil {
			t.Fatal(e)
		}
	}
	n, forms := 0, 0
	call := func(method string, params any) map[string]any {
		n++
		id := n + 2000
		send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		for scanner.Scan() {
			var msg map[string]any
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				continue
			}
			if msg["method"] == "mcpServer/elicitation/request" {
				forms++
				send(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"action": "decline"}})
				continue
			}
			if msg["id"] == float64(id) && msg["method"] == nil {
				if e := msg["error"]; e != nil {
					t.Fatalf("%s: %v", method, e)
				}
				result, _ := msg["result"].(map[string]any)
				return result
			}
		}
		t.Fatalf("%s returned no response: %v", method, scanner.Err())
		return nil
	}
	call("initialize", map[string]any{"clientInfo": map[string]string{"name": "tap-policy-test", "version": "1"}})
	started := call("thread/start", map[string]any{"ephemeral": true, "cwd": work, "approvalPolicy": "never"})
	thread, _ := started["thread"].(map[string]any)
	threadID, _ := thread["id"].(string)
	if threadID == "" {
		t.Fatal("thread/start returned no thread id")
	}
	result := call("mcpServer/tool/call", map[string]any{"server": "tap", "tool": "tap_run", "arguments": identity, "threadId": threadID})
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if forms != 0 {
		t.Fatalf("never policy unexpectedly exposed %d forms", forms)
	}
	if !strings.Contains(string(body), "client declined the approval request") || !strings.Contains(string(body), "effective session policy") {
		t.Fatalf("action refusal or effective policy hint missing: %s", body)
	}
	if _, err := os.Stat(filepath.Join(work, "out", "live.txt")); !os.IsNotExist(err) {
		t.Fatalf("fixture write occurred or status is unknown: %v", err)
	}
	t.Logf("effective policy never, forms %d, fixture write refused; result %s", forms, body)
}
