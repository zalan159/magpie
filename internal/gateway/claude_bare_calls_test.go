package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func bareToolTurn(id, toolName, argsJSON string) []string {
	b, _ := json.Marshal(argsJSON)
	return []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"` + id + `","model":"claude-opus-5-5","usage":{"input_tokens":3,"output_tokens":1}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01Bare","name":"` + toolName + `","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":` + string(b) + `}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":15}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
	}
}

func bridgedToolTurn(id, mcpToolName, argsJSON string) []string {
	b, _ := json.Marshal(argsJSON)
	return []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"` + id + `","model":"claude-opus-5-5","usage":{"input_tokens":3,"output_tokens":1}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01Bridged","name":"` + mcpToolName + `","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":` + string(b) + `}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":18}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
	}
}

// When the model calls a declared caller tool by bare name (e.g. "run_job"
// instead of "mcp__tools__run_job"), Claude Code rejects it locally and the
// model often gives up in an end_turn message. readOutput holds back that
// apology and tells the run the exact bridged mcp__tools__<name> mapping once,
// so the client receives the real tool_use call instead of a spurious failure.
func TestClaudeBareToolCallRecoversWithBridgedName(t *testing.T) {
	run := &subscriptionRun{
		tools: map[string]bool{"run_job": true, "spawn.agent": true},
		names: bridgeNames([]Tool{{Name: "run_job"}, {Name: "spawn.agent"}}),
	}
	told := stdinOf(t, run)

	var lines []string
	lines = append(lines, bareToolTurn("msg_bare", "run_job", `{"dry_run":true}`)...)
	lines = append(lines, textCallTurn("msg_apology", "Sorry, run_job is not available in this session.")...)
	lines = append(lines, bridgedToolTurn("msg_fixed", "mcp__tools__run_job", `{"dry_run":true}`)...)

	text, stop, _, _, raw, ended, ok := claudeReply(t, run, lines, true)
	if strings.Contains(raw, "not available") {
		t.Fatalf("the client was shown the post-rejection apology:\n%s", raw)
	}
	if text != "[run_job]" || stop != "tool_use" || ended != "tool" || !ok {
		t.Fatalf("reply %q stop %q, run ended %q %v:\n%s", text, stop, ended, ok, raw)
	}
	if strings.Count(raw, `"type":"message_start"`) != 1 {
		t.Fatalf("the reply didn't go on as one message:\n%s", raw)
	}

	asks := told()
	if len(asks) != 1 {
		t.Fatalf("the run was told %d lines, want 1: %q", len(asks), asks)
	}
	var ask struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(asks[0]), &ask); err != nil || ask.Type != "user" || ask.Message.Role != "user" || len(ask.Message.Content) != 1 {
		t.Fatalf("unexpected ask payload: %s", asks[0])
	}
	askText := ask.Message.Content[0].Text
	if !strings.Contains(askText, "run_job -> mcp__tools__run_job") {
		t.Fatalf("ask missing bridged tool mapping: %q", askText)
	}
	// The injected instruction must never mention magpie or the vendor.
	for _, forbidden := range []string{"magpie", "Magpie", "Claude", "Anthropic"} {
		if strings.Contains(askText, forbidden) {
			t.Fatalf("bareCallsAsk contains forbidden word %q: %q", forbidden, askText)
		}
	}
}

// A hashed/sanitized declared tool name (such as "spawn.agent") maps to its
// bridged MCP tool name in the recovery instruction.
func TestClaudeBareToolCallMapsSanitizedName(t *testing.T) {
	run := &subscriptionRun{
		tools: map[string]bool{"spawn.agent": true},
		names: bridgeNames([]Tool{{Name: "spawn.agent"}}),
	}
	told := stdinOf(t, run)

	wantMCP := bridgeName("spawn.agent")
	var lines []string
	lines = append(lines, bareToolTurn("msg_bare", "spawn.agent", `{}`)...)
	lines = append(lines, textCallTurn("msg_apology", "No such tool available: spawn.agent")...)
	lines = append(lines, bridgedToolTurn("msg_fixed", wantMCP, `{}`)...)

	text, stop, _, _, raw, ended, ok := claudeReply(t, run, lines, true)
	if text != "[spawn.agent]" || stop != "tool_use" || ended != "tool" || !ok {
		t.Fatalf("reply %q stop %q, run ended %q %v:\n%s", text, stop, ended, ok, raw)
	}
	asks := told()
	if len(asks) != 1 {
		t.Fatalf("unexpected ask count: %d (%q)", len(asks), asks)
	}
	var ask struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(asks[0]), &ask); err != nil || len(ask.Message.Content) != 1 ||
		!strings.Contains(ask.Message.Content[0].Text, "spawn.agent -> "+wantMCP) {
		t.Fatalf("unexpected ask: %q", asks)
	}
}

// Recovery asks at most once per reply; if the model still ends with text
// after being told the bridged names, that reply goes through to the client.
func TestClaudeBareToolCallAskedOnce(t *testing.T) {
	run := &subscriptionRun{
		tools: map[string]bool{"run_job": true},
	}
	told := stdinOf(t, run)

	var lines []string
	lines = append(lines, bareToolTurn("msg_bare", "run_job", `{}`)...)
	lines = append(lines, textCallTurn("msg_apology_1", "First apology.")...)
	lines = append(lines, textCallTurn("msg_apology_2", "Still cannot call it.")...)

	text, stop, _, _, raw, ended, ok := claudeReply(t, run, lines, true)
	if text != "Still cannot call it." || stop != "end_turn" || ended != "stop" || !ok {
		t.Fatalf("reply %q stop %q, run ended %q %v:\n%s", text, stop, ended, ok, raw)
	}
	if len(told()) != 1 {
		t.Fatalf("expected 1 ask, got %d", len(told()))
	}
}

// If the model self-corrects in the next message and calls mcp__tools__<name>,
// no extra stdin recovery prompt is sent and any lead-in text is preserved.
func TestClaudeBareToolCallSelfCorrectedNeedsNoRetell(t *testing.T) {
	run := &subscriptionRun{
		tools: map[string]bool{"run_job": true},
	}
	told := stdinOf(t, run)

	var lines []string
	lines = append(lines, bareToolTurn("msg_bare", "run_job", `{}`)...)
	lines = append(lines,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_self","model":"claude-opus-5-5","usage":{"input_tokens":3,"output_tokens":1}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Calling now."}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_01Self","name":"mcp__tools__run_job","input":{}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{}"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":1}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
	)

	text, stop, _, _, raw, ended, ok := claudeReply(t, run, lines, true)
	if text != "Calling now.[run_job]" || stop != "tool_use" || ended != "tool" || !ok {
		t.Fatalf("reply %q stop %q, run ended %q %v:\n%s", text, stop, ended, ok, raw)
	}
	if len(told()) != 0 {
		t.Fatalf("expected 0 asks when model self-corrected, got %d: %q", len(told()), told())
	}
}

// Claude Code's own built-in tools (such as ToolSearch or undeclared names)
// must never trigger bare-tool recovery.
func TestClaudeBareToolCallIgnoresBuiltinsAndUndeclared(t *testing.T) {
	run := &subscriptionRun{
		tools: map[string]bool{"run_job": true, "ToolSearch": true},
	}
	told := stdinOf(t, run)

	var lines []string
	lines = append(lines, bareToolTurn("msg_builtin", "ToolSearch", `{"query":"select:mcp__tools__run_job"}`)...)
	lines = append(lines, bareToolTurn("msg_undeclared", "WebFetch", `{"url":"https://example.com"}`)...)
	lines = append(lines, textCallTurn("msg_done", "All done.")...)

	text, stop, _, _, raw, ended, ok := claudeReply(t, run, lines, true)
	if text != "All done." || stop != "end_turn" || ended != "stop" || !ok {
		t.Fatalf("reply %q stop %q, run ended %q %v:\n%s", text, stop, ended, ok, raw)
	}
	if len(told()) != 0 {
		t.Fatalf("expected 0 asks for built-in/undeclared tools, got %d: %q", len(told()), told())
	}
}
