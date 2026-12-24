package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	ledgerpkg "pentagi/pkg/ledger"
)

// These patterns are deliberately conservative: they only name a listener that
// a terminal command starts (nc/ncat/netcat, socat, python http.server) and the
// results files an agent references. Claims are visibility only, never a hard
// rejection, so a missed or extra match costs nothing on the run.
var (
	socatListenRE = regexp.MustCompile(`(?i)TCP-LISTEN:(\d{1,5})`)
	httpServerRE  = regexp.MustCompile(`(?i)(?:http\.server|SimpleHTTPServer)\s+(\d{1,5})`)
	ncListenerRE  = regexp.MustCompile(`(?i)\b(?:nc|ncat|netcat)\b[^\n|;&]*-[a-z]*l[a-z]*`)
	ncPortRE      = regexp.MustCompile(`(?:\s-p\s*|\s)(\d{1,5})\b`)
	workResultsRE = regexp.MustCompile(`/work/results/[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*`)
)

// listenerPorts extracts the TCP ports a shell command listens on. It returns
// nothing when the command is not a listener.
func listenerPorts(command string) []string {
	if strings.TrimSpace(command) == "" {
		return nil
	}

	seen := map[string]bool{}
	var ports []string
	add := func(raw string) {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return
		}
		value := strconv.Itoa(port)
		if seen[value] {
			return
		}
		seen[value] = true
		ports = append(ports, value)
	}

	for _, re := range []*regexp.Regexp{socatListenRE, httpServerRE} {
		for _, m := range re.FindAllStringSubmatch(command, -1) {
			add(m[1])
		}
	}
	if ncListenerRE.MatchString(command) {
		for _, m := range ncPortRE.FindAllStringSubmatch(command, -1) {
			add(m[1])
		}
	}

	return ports
}

// resultPaths extracts /work/results/... file references from a blob of text.
func resultPaths(text string) []string {
	if !strings.Contains(text, "/work/results/") {
		return nil
	}

	seen := map[string]bool{}
	var paths []string
	for _, path := range workResultsRE.FindAllString(text, -1) {
		path = strings.TrimRight(path, ".,);:'\"")
		if seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}

	return paths
}

// recordFlowClaims registers listener ports and results files referenced by a
// terminal call in the flow ledger. Nil-safe and best-effort: it only feeds the
// flow-level visibility the scheduler and capacity preflight read.
func recordFlowClaims(ctx context.Context, taskID, subtaskID *int64, toolName string, args json.RawMessage, result string) {
	flow := ledgerpkg.FlowFromContext(ctx)
	if flow == nil {
		return
	}

	owner := claimOwner(taskID, subtaskID)
	command := string(args)

	for _, port := range listenerPorts(command) {
		flow.Claim("port", port, owner)
	}
	for _, path := range resultPaths(command + "\n" + result) {
		flow.Claim("resource", path, owner)
	}
}

// claimOwner renders a stable owner identifier from the optional task and
// subtask ids.
func claimOwner(taskID, subtaskID *int64) string {
	switch {
	case subtaskID != nil:
		return fmt.Sprintf("subtask-%d", *subtaskID)
	case taskID != nil:
		return fmt.Sprintf("task-%d", *taskID)
	default:
		return "flow"
	}
}
