package providers

import (
	"encoding/json"
	"testing"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolProgressSignal_Evidence(t *testing.T) {
	t.Parallel()

	args := json.RawMessage(`{"evidence":{"class":"flag","proof":"HTB{secret}","paths":["/work/root.txt","/work/loot/user.txt"],"sha256":"ABCDEF","command":"cat /root/root.txt"},"message":"done"}`)

	signal, ok := toolProgressSignal(tools.FinalyToolName, args, "")
	require.True(t, ok)
	assert.Equal(t, "evidence", signal.Kind)
	assert.Equal(t, "flag", signal.Class)
	assert.Equal(t, []string{"/work/loot/user.txt", "/work/root.txt"}, signal.Paths)
	assert.Equal(t, "ABCDEF", signal.SHA256)
	require.NotEmpty(t, signal.Fingerprint)

	again, ok := toolProgressSignal(tools.FinalyToolName, args, "")
	require.True(t, ok)
	assert.Equal(t, signal.Fingerprint, again.Fingerprint, "identical evidence yields the same fingerprint")

	reordered := json.RawMessage(`{"evidence":{"class":"flag","proof":"HTB{secret}","paths":["/work/loot/user.txt","/work/root.txt"],"sha256":"ABCDEF","command":"cat /root/root.txt"}}`)
	reorderedSignal, ok := toolProgressSignal(tools.FinalyToolName, reordered, "")
	require.True(t, ok)
	assert.Equal(t, signal.Fingerprint, reorderedSignal.Fingerprint, "the path order does not change the fingerprint")

	for _, tc := range []struct {
		name string
		args string
	}{
		{"a different proof", `{"evidence":{"class":"flag","proof":"HTB{other}","paths":["/work/loot/user.txt","/work/root.txt"],"sha256":"ABCDEF","command":"cat /root/root.txt"}}`},
		{"a different command", `{"evidence":{"class":"flag","proof":"HTB{secret}","paths":["/work/loot/user.txt","/work/root.txt"],"sha256":"ABCDEF","command":"cat /tmp/root.txt"}}`},
		{"a different digest", `{"evidence":{"class":"flag","proof":"HTB{secret}","paths":["/work/loot/user.txt","/work/root.txt"],"sha256":"123456","command":"cat /root/root.txt"}}`},
		{"a different class", `{"evidence":{"class":"shell","proof":"HTB{secret}","paths":["/work/loot/user.txt","/work/root.txt"],"sha256":"ABCDEF","command":"cat /root/root.txt"}}`},
		{"a different path", `{"evidence":{"class":"flag","proof":"HTB{secret}","paths":["/work/other.txt"],"sha256":"ABCDEF","command":"cat /root/root.txt"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other, ok := toolProgressSignal(tools.FinalyToolName, json.RawMessage(tc.args), "")
			require.True(t, ok)
			assert.NotEqual(t, signal.Fingerprint, other.Fingerprint)
		})
	}

	pathsOnly := json.RawMessage(`{"evidence":{"class":"finding-report-evidence","paths":["/work/report.md"]}}`)
	pathsSignal, ok := toolProgressSignal(tools.HackResultToolName, pathsOnly, "")
	require.True(t, ok, "class plus paths is solid evidence")
	assert.Equal(t, "evidence", pathsSignal.Kind)
	assert.Equal(t, []string{"/work/report.md"}, pathsSignal.Paths)
	assert.Equal(t, "", pathsSignal.SHA256)
}

func TestToolProgressSignal_CredentialEvidenceKind(t *testing.T) {
	t.Parallel()

	for _, class := range []string{
		"credential-evidence",
		"session-evidence",
		"valid-access-evidence",
		"auth-bypass-evidence",
		"hash-cracking-evidence",
		"login-proof",
		"token-leak",
	} {
		args := json.RawMessage(`{"evidence":{"class":"` + class + `","proof":"admin:password"}}`)
		signal, ok := toolProgressSignal(tools.FinalyToolName, args, "")
		require.True(t, ok, class)
		assert.Equal(t, "credential", signal.Kind, class)
		assert.Equal(t, class, signal.Class, class)
	}

	for _, class := range []string{
		"flag",
		"http-discovery-evidence",
		"injection-evidence",
		"objective-achieved-evidence",
	} {
		args := json.RawMessage(`{"evidence":{"class":"` + class + `","proof":"proof-value"}}`)
		signal, ok := toolProgressSignal(tools.FinalyToolName, args, "")
		require.True(t, ok, class)
		assert.Equal(t, "evidence", signal.Kind, class)
		assert.Equal(t, class, signal.Class, class)
	}
}

func TestToolProgressSignal_NonSolidEvidenceFallsBack(t *testing.T) {
	t.Parallel()

	classOnly := json.RawMessage(`{"evidence":{"class":"flag"}}`)
	signal, ok := toolProgressSignal(tools.FinalyToolName, classOnly, "")
	assert.False(t, ok, "non-solid evidence with an empty result is not progress")
	assert.Equal(t, subtaskProgressSignal{}, signal)

	fallback, ok := toolProgressSignal(tools.FinalyToolName, classOnly, "completed the subtask")
	require.True(t, ok)
	assert.Equal(t, "output", fallback.Kind, "non-solid evidence falls back to the output signal")

	emptyClass := json.RawMessage(`{"evidence":{"class":"","proof":"whatever","paths":["/work/a.txt"]}}`)
	_, ok = toolProgressSignal(tools.FinalyToolName, emptyClass, " \n\t ")
	assert.False(t, ok, "evidence without a class is not solid")
}

func TestIsMetaProgressTool(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"advice",
		"enricher",
		"enricher_result",
		"search",
		"search_result",
		"search_in_memory",
		"search_guide",
		"store_guide",
		"search_answer",
		"store_answer",
		"search_code",
		"store_code",
		"search_skills",
		"store_skills",
		"list_skills",
		"read_skill",
		"materialize_skill",
		"graphiti_search",
		"search_engagements",
		"search_exploit_chain",
		"memorist",
		"memorist_result",
		"maintenance_result",
		"report_result",
	} {
		assert.True(t, isMetaProgressTool(name), "%s is meta work", name)
	}

	for _, name := range []string{
		"terminal",
		"file",
		"browser",
		"done",
		"hack_result",
		"code_result",
		"pentester",
		"coder",
		"installer",
		"",
		"unknown",
	} {
		assert.False(t, isMetaProgressTool(name), "%s can produce progress", name)
	}
}

func TestToolProgressSignal_MetaToolsNeverProgress(t *testing.T) {
	t.Parallel()

	strongArgs := json.RawMessage(`{"evidence":{"class":"credential-evidence","proof":"admin:password"}}`)
	for _, name := range []string{
		"advice",
		"enricher",
		"enricher_result",
		"search",
		"search_result",
		"search_in_memory",
		"search_guide",
		"store_guide",
		"search_answer",
		"store_answer",
		"search_code",
		"store_code",
		"search_skills",
		"store_skills",
		"list_skills",
		"read_skill",
		"materialize_skill",
		"graphiti_search",
		"search_engagements",
		"search_exploit_chain",
		"memorist",
		"memorist_result",
		"maintenance_result",
		"report_result",
	} {
		signal, ok := toolProgressSignal(name, strongArgs, "output")
		assert.False(t, ok, "%s never rearms the window", name)
		assert.Equal(t, subtaskProgressSignal{}, signal, name)
	}

	for _, name := range []string{
		tools.TerminalToolName,
		tools.FileToolName,
		tools.BrowserToolName,
		tools.FinalyToolName,
		tools.HackResultToolName,
		tools.CodeResultToolName,
		tools.PentesterToolName,
		tools.CoderToolName,
	} {
		_, ok := toolProgressSignal(name, nil, "some target output")
		assert.True(t, ok, "%s can produce progress", name)
	}
}

func TestToolProgressSignal_ArtifactPaths(t *testing.T) {
	t.Parallel()

	readArgs := json.RawMessage(`{"action":"read_file","path":"/work/notes.txt","message":"m"}`)
	signal, ok := toolProgressSignal(tools.FileToolName, readArgs, "line one\n")
	require.True(t, ok)
	assert.Equal(t, "artifact", signal.Kind)
	assert.Equal(t, []string{"/work/notes.txt"}, signal.Paths)
	assert.Empty(t, signal.Class)
	assert.Empty(t, signal.SHA256)
	require.NotEmpty(t, signal.Fingerprint)

	same, ok := toolProgressSignal(tools.FileToolName, readArgs, "line one\n")
	require.True(t, ok)
	assert.Equal(t, signal.Fingerprint, same.Fingerprint, "a repeated identical read yields the same fingerprint")

	changed, ok := toolProgressSignal(tools.FileToolName, readArgs, "line two\n")
	require.True(t, ok)
	assert.NotEqual(t, signal.Fingerprint, changed.Fingerprint, "changed content changes the fingerprint")

	otherPath, ok := toolProgressSignal(tools.FileToolName, json.RawMessage(`{"action":"read_file","path":"/work/other.txt"}`), "line one\n")
	require.True(t, ok)
	assert.Equal(t, []string{"/work/other.txt"}, otherPath.Paths)
	assert.NotEqual(t, signal.Fingerprint, otherPath.Fingerprint, "a different path changes the fingerprint")

	quoted, ok := toolProgressSignal(tools.FileToolName, json.RawMessage(`{"action":"read_file","path":"\"/work/notes.txt\""}`), "line one\n")
	require.True(t, ok)
	assert.Equal(t, []string{"/work/notes.txt"}, quoted.Paths, "the redundant quoting slip is unwrapped")
	assert.Equal(t, signal.Fingerprint, quoted.Fingerprint)

	writeSignal, ok := toolProgressSignal(tools.FileToolName, json.RawMessage(`{"action":"write_file","path":"/work/out.txt","content":"x"}`), "")
	require.True(t, ok, "an artifact path counts even with an empty result")
	assert.Equal(t, "artifact", writeSignal.Kind)
	assert.Equal(t, []string{"/work/out.txt"}, writeSignal.Paths)
	require.NotEmpty(t, writeSignal.Fingerprint)
}

func TestToolProgressSignal_TerminalOutputFileArtifact(t *testing.T) {
	t.Parallel()

	args := json.RawMessage(`{"input":"nmap -p- 10.0.0.1","cwd":"/work","detach":true,"output_file":"/work/results/scan.log","timeout":3600,"message":"m"}`)
	signal, ok := toolProgressSignal(tools.TerminalToolName, args, "")
	require.True(t, ok)
	assert.Equal(t, "artifact", signal.Kind)
	assert.Equal(t, []string{"/work/results/scan.log"}, signal.Paths)
	assert.Empty(t, signal.Class)
	require.NotEmpty(t, signal.Fingerprint)

	same, ok := toolProgressSignal(tools.TerminalToolName, args, "")
	require.True(t, ok)
	assert.Equal(t, signal.Fingerprint, same.Fingerprint)

	noOutputFile := json.RawMessage(`{"input":"id","cwd":"/work","message":"m"}`)
	outputSignal, ok := toolProgressSignal(tools.TerminalToolName, noOutputFile, "uid=0(root)")
	require.True(t, ok)
	assert.Equal(t, "output", outputSignal.Kind)
	assert.Empty(t, outputSignal.Paths)
}

func TestToolProgressSignal_OutputFingerprint(t *testing.T) {
	t.Parallel()

	args := json.RawMessage(`{"input":"id","cwd":"/work","message":"m"}`)
	first, ok := toolProgressSignal(tools.TerminalToolName, args, "uid=1000(user) gid=1000(user)")
	require.True(t, ok)
	assert.Equal(t, "output", first.Kind)
	assert.Equal(t, outputFingerprint(tools.TerminalToolName+"\x00uid=1000(user) gid=1000(user)"), first.Fingerprint,
		"the fallback reuses the ledger output fingerprint")
	assert.Empty(t, first.Paths)

	again, ok := toolProgressSignal(tools.TerminalToolName, args, "uid=1000(user) gid=1000(user)")
	require.True(t, ok)
	assert.Equal(t, first.Fingerprint, again.Fingerprint, "identical output yields the same fingerprint")

	different, ok := toolProgressSignal(tools.TerminalToolName, args, "uid=0(root) gid=0(root)")
	require.True(t, ok)
	assert.NotEqual(t, first.Fingerprint, different.Fingerprint, "different output yields a different fingerprint")

	otherTool, ok := toolProgressSignal(tools.BrowserToolName, nil, "uid=1000(user) gid=1000(user)")
	require.True(t, ok)
	assert.NotEqual(t, first.Fingerprint, otherTool.Fingerprint, "the tool name is part of the fingerprint")
}

func TestToolProgressSignal_EmptyResultWithoutEvidenceIsNotProgress(t *testing.T) {
	t.Parallel()

	for _, result := range []string{"", "   \n\t  "} {
		signal, ok := toolProgressSignal(tools.TerminalToolName, json.RawMessage(`{"input":"ls","cwd":"/work","message":"m"}`), result)
		assert.False(t, ok)
		assert.Equal(t, subtaskProgressSignal{}, signal)
	}

	signal, ok := toolProgressSignal(tools.BrowserToolName, nil, "   ")
	assert.False(t, ok)
	assert.Equal(t, subtaskProgressSignal{}, signal)
}

func TestToolProgressSignal_MalformedArgsTolerated(t *testing.T) {
	t.Parallel()

	for _, args := range []json.RawMessage{
		nil,
		json.RawMessage(``),
		json.RawMessage(`{"evidence":`),
		json.RawMessage(`not json`),
		json.RawMessage(`[]`),
		json.RawMessage(`null`),
		json.RawMessage(`{"evidence":"a string"}`),
		json.RawMessage(`{"evidence":["credential-evidence"]}`),
		json.RawMessage(`{"evidence":null}`),
		json.RawMessage(`{"path":123,"output_file":false}`),
	} {
		signal, ok := toolProgressSignal(tools.TerminalToolName, args, "some output")
		require.True(t, ok, "malformed args %q still fall back to the output signal", string(args))
		assert.Equal(t, "output", signal.Kind, string(args))
		assert.NotEmpty(t, signal.Fingerprint, string(args))

		_, ok = toolProgressSignal(tools.TerminalToolName, args, "")
		assert.False(t, ok, string(args))
	}

	signal, ok := toolProgressSignal(tools.FileToolName, json.RawMessage(`{"action":"read_file","path":123}`), "content")
	require.True(t, ok)
	assert.Equal(t, "output", signal.Kind, "a wrongly typed path degrades to output, not artifact")
	assert.Empty(t, signal.Paths)
}
