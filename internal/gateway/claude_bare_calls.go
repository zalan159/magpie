package gateway

import (
	"slices"
	"strings"
)

// A run exposes the caller's tools through the bridge MCP server under
// bridgeMCPPrefix ("mcp__tools__"), with Claude Code's own built-in tools
// disabled (--tools ""). When the caller's system prompt or conversation
// history refers to tools by their bare declared names (for example
// "run_job" or "Bash"), the model can emit a tool_use block with the
// bare name instead of bridgeName(name).
//
// Because toolStart previously treated any unprefixed tool_use as Claude
// Code's own internal tool, Claude Code rejected it locally ("No such tool
// available: <name>" or "<name> is disabled for this session") and the model
// often gave up and told the user its tools were unavailable.
//
// bareCallsAsk is sent once on the run's stdin when a turn called declared
// caller tool(s) by bare name and ended without making a bridged call, so
// the model immediately retries with the full mcp__tools__<name> names.
func bareCallsAsk(names []string) string {
	var b strings.Builder
	b.WriteString("Your last attempt called declared tool(s) by bare name, which is unavailable directly:\n")
	for _, n := range names {
		b.WriteString("- ")
		b.WriteString(n)
		b.WriteString(" -> ")
		b.WriteString(bridgeName(n))
		b.WriteByte('\n')
	}
	b.WriteString("All tools in this environment are exposed under the " + bridgeMCPPrefix +
		" prefix (load deferred tools via ToolSearch if needed). Make the call(s) now using the full " +
		bridgeMCPPrefix + "<name> name(s).")
	return b.String()
}

// appendUniqueName appends name to dst if it is not already present.
func appendUniqueName(dst []string, name string) []string {
	if name == "" || slices.Contains(dst, name) {
		return dst
	}
	return append(dst, name)
}
