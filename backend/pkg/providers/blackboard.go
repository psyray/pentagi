package providers

import (
	"fmt"
	"strings"
	"sync"
)

const (
	blackboardMaxEntries   = 20
	blackboardEntryMaxText = 240
	blackboardDefaultBytes = 1600
)

type blackboardEntry struct {
	tool string
	text string
}

// flowBlackboard keeps a small, bounded, deduplicated trail of recent tool
// observations of a flow. Fresh worker chains and parallel subtasks can use it
// as stigmergic state: what was discovered by earlier workers survives even when
// they do not share a message chain, and Graphiti ingestion cannot hide it.
type flowBlackboard struct {
	mu      sync.Mutex
	entries []blackboardEntry
	seen    map[string]struct{}
}

func newFlowBlackboard() *flowBlackboard {
	return &flowBlackboard{seen: make(map[string]struct{})}
}

func (b *flowBlackboard) Observe(tool, result string) bool {
	if b == nil {
		return false
	}

	text := strings.TrimSpace(result)
	if text == "" {
		return false
	}
	fingerprint := outputFingerprint(tool + "\x00" + text)
	if fingerprint == "" {
		return false
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.seen[fingerprint]; ok {
		return false
	}
	if len(b.entries) >= blackboardMaxEntries {
		oldest := b.entries[0].tool + "\x00" + b.entries[0].text
		delete(b.seen, outputFingerprint(oldest))
		b.entries = b.entries[1:]
	}
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	if len(text) > blackboardEntryMaxText {
		text = text[:blackboardEntryMaxText] + "..."
	}
	b.seen[fingerprint] = struct{}{}
	b.entries = append(b.entries, blackboardEntry{tool: tool, text: text})

	return true
}

func (b *flowBlackboard) Summary(maxBytes int) string {
	if b == nil {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = blackboardDefaultBytes
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) == 0 {
		return ""
	}

	lines := make([]string, 0, len(b.entries))
	used := 0
	for idx := len(b.entries) - 1; idx >= 0; idx-- {
		line := fmt.Sprintf("- %s: %s", b.entries[idx].tool, b.entries[idx].text)
		if used+len(line)+1 > maxBytes && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		used += len(line) + 1
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}

	return "## Flow blackboard (recent tool observations, bounded)\n" + strings.Join(lines, "\n")
}
