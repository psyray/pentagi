package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"pentagi/pkg/database/knowledge/limits"
	"pentagi/pkg/graph/model"
)

// FileOp is a type alias (not a distinct type) for String: it shares the
// exact same lenient UnmarshalJSON, so every FileOp value - including the
// ReadFile/WriteFile/EditFile constants below - automatically benefits from
// the quote-unwrapping behaviour documented on String, with zero changes
// needed at any existing call site (switches, comparisons, assignments)
// elsewhere in the codebase.
type FileOp = String

const (
	ReadFile  FileOp = "read_file"
	WriteFile FileOp = "write_file"
	EditFile  FileOp = "edit_file"
)

// FileAction's field descriptions are layered on purpose, each one adding
// only what the level above doesn't already say: the tool description (see
// registry.go) gives the read/write/edit decision; Action's enum values name
// which payload field each one consumes; Content/Diff each spec out the
// format of their own payload. Path/Message never vary by action, so they're
// described once, action-agnostically.
type FileAction struct {
	Action  FileOp `json:"action" jsonschema:"required,type=string,enum=read_file,enum=write_file,enum=edit_file" jsonschema_description:"'read_file' reads the file (no other field needed). 'write_file' overwrites it with 'content' (the whole file). 'edit_file' applies the patch in 'diff' (existing content elsewhere is untouched)."`
	Content string `json:"content,omitempty" jsonschema_description:"write_file only: the complete new file content (not a diff, not a partial update)."`
	Diff    String `json:"diff,omitempty" jsonschema:"type=string" jsonschema_description:"edit_file only: unified-diff hunk(s) - '@@ -old +new @@' header, then ' '/'-'/'+' lines. Always keep at least one unchanged context line so the location is unambiguous; context/removed lines must match the file's current content verbatim (read_file first). Header line numbers are only a hint - the line text is what must match."`
	Path    String `json:"path" jsonschema:"required,type=string" jsonschema_description:"Absolute path to the file, taken literally. This field is not run through a shell, so command substitutions, variables and globs would become part of the filename - resolve them with the terminal tool first and pass the result."`
	Message string `json:"message" jsonschema:"required,title=File action message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary describing what you are reading, writing, or editing and why. Written in the engagement language declared by your system prompt."`
}

// BrowserAction is a type alias for String - see the FileOp comment above.
type BrowserAction = String

const (
	Markdown BrowserAction = "markdown"
	HTML     BrowserAction = "html"
	Links    BrowserAction = "links"
)

type Browser struct {
	Url     string        `json:"url" jsonschema:"required" jsonschema_description:"URL to open in the browser"`
	Action  BrowserAction `json:"action" jsonschema:"required,type=string,enum=markdown,enum=html,enum=links" jsonschema_description:"Action to perform in the browser. 'markdown' - Returns the content of the page in markdown format. 'html' - Returns the content of the page in html format. 'links' - Get the list of all URLs on the page to be used in later calls (e.g., open search results after the initial search lookup)."`
	Message string        `json:"message" jsonschema:"required,title=Browser action message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary describing what content you are fetching, in which format, and why. Written in the engagement language declared by your system prompt."`
}

type SubtaskInfo struct {
	Title         string  `json:"title" jsonschema:"required,title=Subtask title" jsonschema_description:"Engagement-log plan entry — short title of this subtask capturing its main goal as it appears in the engagement plan. Written in the engagement language declared by your system prompt."`
	Description   string  `json:"description" jsonschema:"required,title=Subtask to complete" jsonschema_description:"Engagement-log plan entry — full description of this subtask (instructions, rules, requirements, success criteria) as it appears in the engagement plan. Written in the engagement language declared by your system prompt."`
	Type          string  `json:"type,omitempty" jsonschema:"title=Subtask type" jsonschema_description:"Optional plan step, one kebab-case value from: recon, enumeration, vulnerability-analysis, web-testing, exploitation, credential-access, privilege-escalation, lateral-movement, collection, exfiltration, persistence, research, analysis, verification, setup, coding, reporting. Omit when none fits; never invent a value."`
	Evidence      Strings `json:"evidence,omitempty" jsonschema:"title=Expected evidence classes" jsonschema_description:"Optional list (0-3) of proof classes this subtask is expected to produce, e.g. http-discovery-evidence, injection-evidence, credential-evidence, objective-achieved-evidence. Omit when the subtask produces no specific proof."`
	BudgetSeconds Int64   `json:"budget_seconds,omitempty" jsonschema:"title=Planned time budget (seconds)" jsonschema_description:"Optional planned wall-clock allowance for this subtask, in seconds (e.g. 600 for 10 minutes). Omit when the task has no time budget."`
	DependsOn     []int64 `json:"depends_on,omitempty" jsonschema:"title=Subtask dependencies" jsonschema_description:"Optional list of prerequisite subtask IDs that must finish before this subtask starts. Omit when there is no dependency; independent subtasks stay without dependencies so they can run in parallel."`
	ParallelGroup string  `json:"parallel_group,omitempty" jsonschema:"title=Parallel group" jsonschema_description:"Optional label grouping independent subtasks that may run concurrently (for example 'recon-hosts'). Never put dependent subtasks in the same group."`
	Unblocks      string  `json:"unblocks,omitempty" jsonschema:"title=Blocked track this credential unlocks" jsonschema_description:"Required for credential-access or cracking subtasks (credential-access type, or a task mentioning john, hashcat, hydra, medusa, brute-force, password cracking, crack the hash, hash cracking): name the blocked track this credential unlocks or the new hypothesis it tests. Empty for other subtasks."`
}

type SubtaskList struct {
	Subtasks SubtaskInfos `json:"subtasks" jsonschema:"required,title=Subtasks to complete" jsonschema_description:"Ordered list of subtasks produced by decomposing the task. Each subtask's title and description are engagement-log plan entries (see SubtaskInfo) — written in the engagement language declared by your system prompt."`
	Message  string       `json:"message" jsonschema:"required,title=Subtask generation result" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary on the generation result and the main goal of the plan. Written in the engagement language declared by your system prompt."`
}

// SubtaskOperationType defines the type of operation to perform on a subtask.
// It is a type alias for String - see the FileOp comment above.
type SubtaskOperationType = String

const (
	SubtaskOpAdd     SubtaskOperationType = "add"
	SubtaskOpRemove  SubtaskOperationType = "remove"
	SubtaskOpModify  SubtaskOperationType = "modify"
	SubtaskOpReorder SubtaskOperationType = "reorder"
)

// SubtaskOperation defines a single operation on the subtask list for delta-based refinement
type SubtaskOperation struct {
	Op            SubtaskOperationType `json:"op" jsonschema:"required,type=string,enum=add,enum=remove,enum=modify,enum=reorder" jsonschema_description:"Operation type: 'add' creates a new subtask, 'remove' deletes a subtask by ID, 'modify' updates title/description of existing subtask, 'reorder' moves a subtask to a different position"`
	ID            *int64               `json:"id,omitempty" jsonschema:"title=Subtask ID" jsonschema_description:"ID of existing subtask (required for remove/modify/reorder operations)"`
	AfterID       *int64               `json:"after_id,omitempty" jsonschema:"title=Insert after ID" jsonschema_description:"For add/reorder: insert after this subtask ID (null/0 = insert at beginning)"`
	Title         string               `json:"title,omitempty" jsonschema:"title=New title" jsonschema_description:"Engagement-log plan entry — new subtask title (required for add, optional for modify). Written in the engagement language declared by your system prompt."`
	Description   string               `json:"description,omitempty" jsonschema:"title=New description" jsonschema_description:"Engagement-log plan entry — new subtask description (required for add, optional for modify). Written in the engagement language declared by your system prompt."`
	Type          string               `json:"type,omitempty" jsonschema:"title=Subtask type" jsonschema_description:"Optional plan step (same vocabulary as SubtaskInfo.type). For 'add' set it when relevant; for 'modify' set it to change it, leave empty to keep the existing value, use 'none' to clear it."`
	Evidence      Strings              `json:"evidence,omitempty" jsonschema:"title=Expected evidence classes" jsonschema_description:"Optional list of proof classes (same vocabulary as SubtaskInfo.evidence). For 'add' set it when relevant; for 'modify' set it to replace it, leave empty to keep the existing value."`
	BudgetSeconds Int64                `json:"budget_seconds,omitempty" jsonschema:"title=Planned time budget (seconds)" jsonschema_description:"Optional planned wall-clock allowance in seconds (same meaning as SubtaskInfo.budget_seconds)."`
	DependsOn     []int64              `json:"depends_on,omitempty" jsonschema:"title=Subtask dependencies" jsonschema_description:"Optional prerequisite subtask IDs (same meaning as SubtaskInfo.depends_on)."`
	ParallelGroup string               `json:"parallel_group,omitempty" jsonschema:"title=Parallel group" jsonschema_description:"Optional parallel group label (same meaning as SubtaskInfo.parallel_group). For 'modify' set it to change it, leave empty to keep the existing value, use 'none' to clear it."`
	Unblocks      string               `json:"unblocks,omitempty" jsonschema:"title=Blocked track this credential unlocks" jsonschema_description:"Required for credential-access or cracking operations (same meaning as SubtaskInfo.unblocks): name the blocked track the credential unlocks or the new hypothesis it tests. For 'add' set it when relevant; for 'modify' set it to change it, leave empty to keep the existing value, use 'none' to clear it."`
}

type SubtaskInfoPatch struct {
	ID int64 `json:"id,omitempty" jsonschema:"title=Subtask ID" jsonschema_description:"ID of the subtask (populated by the system for existing subtasks)"`
	SubtaskInfo
}

// SubtaskPatch is the delta-based refinement output for modifying subtask lists
type SubtaskPatch struct {
	Operations SubtaskOperations `json:"operations" jsonschema:"required" jsonschema_description:"List of operations to apply to the current subtask list. Empty array means no changes needed. Each operation's title/description, when present, is an engagement-log plan entry (see operations)."`
	Message    string            `json:"message" jsonschema:"required,title=Refinement summary" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary on the changes made and the justification for the modifications. Written in the engagement language declared by your system prompt."`
}

// MaxSubtaskPatchOperations bounds a single refiner patch. Larger rewrites
// must be split across refinement rounds so a patch stays auditable and cannot
// mass-rewrite the plan in one response.
const MaxSubtaskPatchOperations = 12

type TaskResult struct {
	// Success is a pointer so an omitted field is distinguishable from false.
	// It decides whether the task is recorded as finished or failed, and a model
	// that leaves it out must be asked again rather than have a failure assumed.
	Success *Bool  `json:"success" jsonschema:"title=Execution result,type=boolean" jsonschema_description:"True if the task was executed successfully and its objective was reached"`
	Result  string `json:"result" jsonschema:"required,title=Task result description" jsonschema_description:"Engagement-log closing entry — fully detailed write-up of the task/subtask outcome (what was achieved or why it failed). Written in the engagement language declared by your system prompt."`
	Message string `json:"message" jsonschema:"required,title=Task result message" jsonschema_description:"Engagement-log closing summary — a concise 1-2 sentence recap of the outcome and the path taken to reach the goal. Written in the engagement language declared by your system prompt."`
}

const (
	toolCallFieldEnd     = `</parameter>`
	toolCallMessageStart = `<parameter name="message">`
	toolCallFieldStart   = `<parameter name=`
)

// splitLeakedMessage recovers a message a model wrote inside the result after closing the field as markup.
// The message tag must follow the closing tag with only whitespace between them; anything else is a quotation.
func splitLeakedMessage(result, message string) (string, string) {
	if message != "" {
		return result, message
	}

	end := strings.Index(result, toolCallFieldEnd)
	if end < 0 {
		return result, message
	}

	rest := result[end+len(toolCallFieldEnd):]
	start := strings.Index(rest, toolCallMessageStart)
	if start < 0 || strings.TrimSpace(rest[:start]) != "" {
		return result, message
	}

	return strings.TrimRight(result[:end], " \t\r\n"), strings.TrimSpace(rest[start+len(toolCallMessageStart):])
}

func (t *TaskResult) UnmarshalJSON(data []byte) error {
	type plain TaskResult

	var parsed plain
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}

	*t = TaskResult(parsed)
	t.Result, t.Message = splitLeakedMessage(t.Result, t.Message)

	return nil
}

func (d *Done) UnmarshalJSON(data []byte) error {
	type plain Done

	var parsed plain
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}

	*d = Done(parsed)
	d.Result, d.Message = splitLeakedMessage(d.Result, d.Message)

	return nil
}

func (s *SearchResult) UnmarshalJSON(data []byte) error {
	type plain SearchResult

	var parsed plain
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}

	*s = SearchResult(parsed)
	s.Result, s.Message = splitLeakedMessage(s.Result, s.Message)

	return nil
}

type AskUser struct {
	Message string `json:"message" jsonschema:"required,title=Question for user" jsonschema_description:"Engagement-log entry — clarification question or any other information addressed to the engagement coordinator. Written in the engagement language declared by your system prompt."`
}

// Evidence is the optional structured proof carried by a closing tool result.
// A solid evidence lets the harness accept a closure deterministically instead
// of asking the completion critic to re-evaluate the whole bundle.
type Evidence struct {
	Class   string   `json:"class,omitempty" jsonschema_description:"Evidence class or kind (for example flag, shell, file, credential, vulnerability)."`
	Proof   string   `json:"proof,omitempty" jsonschema_description:"Concrete proof observed from the target (flag value, command output excerpt, file content digest, response marker)."`
	Paths   []string `json:"paths,omitempty" jsonschema_description:"Filesystem paths of the produced artifacts, when the evidence is a file or report."`
	SHA256  string   `json:"sha256,omitempty" jsonschema_description:"SHA-256 digest of the produced artifact, when available."`
	Command string   `json:"command,omitempty" jsonschema_description:"Exact command that produced or verified the evidence."`
}

// Solid reports whether the evidence names a class and a verifiable proof.
func (e *Evidence) Solid() bool {
	if e == nil {
		return false
	}

	return strings.TrimSpace(e.Class) != "" && (strings.TrimSpace(e.Proof) != "" ||
		strings.TrimSpace(e.SHA256) != "" || len(e.Paths) > 0)
}

type Done struct {
	// Success is a pointer for the reason TaskResult.Success is.
	Success  *Bool     `json:"success" jsonschema:"title=Execution result,type=boolean" jsonschema_description:"True if the subtask was executed successfully and its objective was reached"`
	Result   string    `json:"result" jsonschema:"required,title=Subtask result description" jsonschema_description:"Engagement-log closing entry — fully detailed write-up of the subtask outcome (what was achieved or why it failed). Written in the engagement language declared by your system prompt."`
	Evidence *Evidence `json:"evidence,omitempty" jsonschema_description:"Optional structured proof of the objective reached: class, concrete proof (flag/output/marker), artifact paths, sha256, command. A solid evidence lets the harness accept the closure without an LLM critic."`
	Message  string    `json:"message" jsonschema:"required,title=Subtask result message" jsonschema_description:"Engagement-log closing summary — a concise 1-2 sentence recap of the subtask outcome. Written in the engagement language declared by your system prompt."`
}

type TerminalAction struct {
	Input      string `json:"input" jsonschema:"required" jsonschema_description:"Command to be run in the docker container terminal according to the command-execution rules"`
	Cwd        string `json:"cwd" jsonschema:"required" jsonschema_description:"Custom current working directory to execute the command in, or the default directory if not specified"`
	Detach     Bool   `json:"detach" jsonschema:"required,type=boolean" jsonschema_description:"Set to true for INTERACTIVE or LONG-RUNNING commands: shells (msfconsole, bash, python), listeners (nc -lvnp, socat TCP-LISTEN), servers (python -m http.server, php -S), monitors (tcpdump, tail -f). Also set true for LONG BATCH jobs that would exceed the timeout (content or vhost fuzzing over a large wordlist, brute force, full scans): start them in the background, write results to a file, and poll that file in a later call. When true: command runs in background, you get immediate confirmation, no stdout/stderr captured. When false: command must complete within timeout and return output. For quick batch commands (nmap, curl, ls) use false"`
	Timeout    Int64  `json:"timeout" jsonschema:"required,type=integer" jsonschema_description:"Execution time limit in seconds. Use 0 value to apply the configured server default timeout. Explicit positive values are accepted up to 10800 seconds (3 hours); any value outside the 1–10800 range or non-positive is replaced by the server default. For commands that may run for minutes (content/vhost fuzzing over a large wordlist, brute force, full scans), do NOT rely on this deadline: run them with detach=true and poll the output file. If you must run such a command in blocking mode, bound it yourself with the shell timeout utility using SIGKILL so it always stops, a few seconds below this parameter: 'timeout -s KILL 235 ffuf ...'. A plain 'timeout N' sends SIGTERM, which some tools ignore (notably ffuf's interactive console) so the run is then killed by this deadline and its output, including its -o file, is lost; for ffuf add -noninteractive so SIGTERM is honoured again"`
	OutputFile string `json:"output_file" jsonschema:"type=string" jsonschema_description:"Optional absolute path inside the container. When set, the command's stdout and stderr are streamed to this file as well as shown here, so the output of a long or long-running command can be polled from the file even after the tool returns or times out. Give an absolute path under the flow workspace (for example /work/results/scan.log). Do NOT combine it with interactive commands, which need the terminal. Typical use: detach=true plus output_file to start a long scan in the background, then read the file with the file tool or tail in a later call."`
	Message    string `json:"message" jsonschema:"required,title=Terminal command message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining what you intend to achieve by running this command. Written in the engagement language declared by your system prompt."`
}

type AskAdvice struct {
	Question string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — detailed question for the senior mentor describing the issue and what you need to figure out. Always written in English; never translated."`
	Code     string `json:"code" jsonschema_description:"Technical-channel excerpt — optional code snippet relevant to the question. Preserve verbatim; do not translate code or comments."`
	Output   string `json:"output" jsonschema_description:"Technical-channel excerpt — optional stdout/stderr excerpt relevant to the question. Preserve verbatim."`
	Enrich   Bool   `json:"enrich,omitempty" jsonschema:"type=boolean" jsonschema_description:"Optional (default false): set true to ask the context enricher to gather supplementary historical memory and knowledge-graph context before the adviser answers. Leave false for a direct adviser answer; you already have the target tools yourself."`
	Message  string `json:"message" jsonschema:"required,title=Ask advice message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining what you are asking the mentor and why. Written in the engagement language declared by your system prompt."`
}

type ComplexSearch struct {
	Question string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — research question for the researcher specialist with full context, target content type, and required structure. Always written in English; never translated."`
	Message  string `json:"message" jsonschema:"required,title=Search query message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the research question. Written in the engagement language declared by your system prompt."`
}

type SearchAction struct {
	Query      string `json:"query" jsonschema:"required" jsonschema_description:"Technical-channel payload — query for the specific search engine (google, duckduckgo, tavily, traversaal, perplexity, serper, etc.). ALWAYS written in English regardless of the engagement language: internet sources are predominantly indexed in English and non-English queries return poor or empty results. Short and exact queries return better results."`
	MaxResults Int64  `json:"max_results" jsonschema:"required,type=integer" jsonschema_description:"Maximum number of results to return (minimum 1; maximum 10; default 5)"`
	Message    string `json:"message" jsonschema:"required,title=Search query message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining the expected result and how it advances the goal. Written in the engagement language declared by your system prompt."`
}

type SearchResult struct {
	Result  string `json:"result" jsonschema:"required,title=Search result" jsonschema_description:"Technical-channel payload — fully detailed search report (or error explanation) returned to the calling agent for further reasoning. Always written in English; never translated."`
	Message string `json:"message" jsonschema:"required,title=Search result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with a short summary of the result. Written in the engagement language declared by your system prompt."`
}

type SploitusAction struct {
	Query       string `json:"query" jsonschema:"required" jsonschema_description:"Technical-channel payload — search query for Sploitus (e.g. 'ssh', 'apache 2.4', 'CVE-2021-44228'). ALWAYS written in English; the Sploitus index is English-only. Short and precise queries return the best results."`
	ExploitType String `json:"exploit_type,omitempty" jsonschema:"type=string,enum=exploits,enum=tools" jsonschema_description:"What to search for: 'exploits' (default) for exploit code and PoCs, 'tools' for offensive security tools"`
	Sort        String `json:"sort,omitempty" jsonschema:"type=string,enum=default,enum=date,enum=score" jsonschema_description:"Result ordering: 'default' (relevance), 'date' (newest first), 'score' (highest CVSS first)"`
	MaxResults  Int64  `json:"max_results" jsonschema:"required,type=integer" jsonschema_description:"Maximum number of results to return (minimum 1; maximum 25; default 10)"`
	Message     string `json:"message" jsonschema:"required,title=Search query message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining the expected result and how it advances the goal. Written in the engagement language declared by your system prompt."`
}

// WebSearchAction is the LLM-facing schema for the unified web_search tool. The agent
// supplies a query and an intent `mode`; web_search selects the concrete engine,
// retries transient failures, and falls back across providers automatically.
type WebSearchAction struct {
	Query       string `json:"query" jsonschema:"required" jsonschema_description:"Technical-channel payload — the search query. ALWAYS written in English regardless of the engagement language: internet sources and the underlying engines are indexed in English and non-English queries return poor or empty results. Keep it short and keyword-focused."`
	Mode        String `json:"mode,omitempty" jsonschema:"type=string,enum=links,enum=answer,enum=research,enum=exploit" jsonschema_description:"What you need back (default 'answer'). 'links' — a list of source links with snippets (fastest/cheapest). 'answer' — a synthesized answer over live sources. 'research' — deep multi-source analysis with reasoning (most thorough). 'exploit' — exploit code, PoCs, and offensive tools. web_search picks the concrete engine for you and falls back automatically; you do NOT name an engine."`
	MaxResults  Int64  `json:"max_results,omitempty" jsonschema:"type=integer" jsonschema_description:"Maximum number of results to return (1–25; default 5). Ignored by answer/research engines that return a single synthesized answer."`
	ExploitType String `json:"exploit_type,omitempty" jsonschema:"type=string,enum=exploits,enum=tools" jsonschema_description:"exploit mode only: 'exploits' (default) for exploit code and PoCs, 'tools' for offensive-security tools."`
	Sort        String `json:"sort,omitempty" jsonschema:"type=string,enum=default,enum=date,enum=score" jsonschema_description:"exploit mode only: result ordering — 'default' (relevance), 'date' (newest first), 'score' (highest CVSS first)."`
	Message     string `json:"message" jsonschema:"required,title=Search query message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining the expected result and how it advances the goal. Written in the engagement language declared by your system prompt."`
}

type SearchExploitChainAction struct {
	ID      string `json:"id,omitempty" jsonschema_description:"Exact chain id (e.g. 'log4shell-jndi-callback'). Use it when you already know the chain; it ignores the other selectors."`
	CVE     string `json:"cve,omitempty" jsonschema_description:"Technical-channel payload — CVE id to look up (e.g. 'CVE-2021-44228'). Case-insensitive. ALWAYS written in English."`
	Product string `json:"product,omitempty" jsonschema_description:"Technical-channel payload — product, technology or affected-version substring (e.g. 'log4j', 'jwt', 'apache'). Case-insensitive. ALWAYS written in English."`
	Tag     string `json:"tag,omitempty" jsonschema_description:"Technical-channel payload — a single vulnerability-class tag (e.g. 'jwt', 'traversal', 'redirect', 'rce'). Case-insensitive. ALWAYS written in English."`
	Query   string `json:"query,omitempty" jsonschema_description:"Technical-channel payload — free-text lookup; every whitespace-separated token must match the chain's name, product, tags, CVEs or description (AND semantics). Short and keyword-focused. ALWAYS written in English."`
	Message string `json:"message" jsonschema:"required,title=Exploit chain lookup message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining which CVE, product or vulnerability class you are looking up and why. Written in the engagement language declared by your system prompt."`
}

type GraphitiSearchAction struct {
	SearchType     String   `json:"search_type" jsonschema:"required,type=string,enum=temporal_window,enum=entity_relationships,enum=diverse_results,enum=episode_context,enum=successful_tools,enum=recent_context,enum=entity_by_label" jsonschema_description:"Type of search to perform: temporal_window (time-bounded search), entity_relationships (graph traversal from an entity), diverse_results (anti-redundancy search), episode_context (full agent reasoning and tool outputs), successful_tools (proven techniques), recent_context (latest findings), entity_by_label (type-specific entity search, REQUIRES node_labels)"`
	Query          string   `json:"query" jsonschema:"required" jsonschema_description:"Technical-channel payload — natural language query against the team's temporal knowledge graph. REQUIRED for EVERY search_type, including entity_relationships/entity_by_label: it re-ranks/filters the graph traversal, it is never optional just because center_node_uuid or node_labels is set. ALWAYS written in English regardless of the engagement language: the graph is indexed in English and shared across all engagements; non-English queries will fail to retrieve stored episodic memory."`
	MaxResults     *Int64   `json:"max_results,omitempty" jsonschema:"title=Maximum Results,type=integer" jsonschema_description:"Maximum number of results to return (default varies by search type)"`
	TimeStart      string   `json:"time_start,omitempty" jsonschema_description:"Start of time window (ISO 8601 format, required for temporal_window)"`
	TimeEnd        string   `json:"time_end,omitempty" jsonschema_description:"End of time window (ISO 8601 format, required for temporal_window)"`
	CenterNodeUUID string   `json:"center_node_uuid,omitempty" jsonschema_description:"REQUIRED for entity_relationships. Copy verbatim from the 'UUID:' field of an entity/community returned by an EARLIER graphiti_search call in this conversation (any search_type). NEVER invent one — not a flow/task ID, hostname, or title; if no prior result yielded a UUID, run recent_context/entity_by_label first"`
	MaxDepth       *Int64   `json:"max_depth,omitempty" jsonschema:"title=Maximum Depth,type=integer" jsonschema_description:"Maximum graph traversal depth (default: 2, max: 3, for entity_relationships)"`
	NodeLabels     []string `json:"node_labels,omitempty" jsonschema_description:"Filter to specific node types — EXACT taxonomy names, PascalCase singular (e.g., ['Host', 'Service', 'Vulnerability']). REQUIRED (non-empty) when search_type is entity_by_label; optional filter otherwise"`
	EdgeTypes      []string `json:"edge_types,omitempty" jsonschema_description:"Filter to specific relationship types — EXACT taxonomy names, UPPER_SNAKE_CASE (e.g., ['HAS_PORT', 'HAS_VULNERABILITY'])"`
	DiversityLevel String   `json:"diversity_level,omitempty" jsonschema:"type=string,enum=low,enum=medium,enum=high" jsonschema_description:"How much diversity to prioritize (default: medium, for diverse_results)"`
	MinMentions    *Int64   `json:"min_mentions,omitempty" jsonschema:"title=Minimum Mentions,type=integer" jsonschema_description:"Minimum episode mentions (default: 2, for successful_tools)"`
	RecencyWindow  String   `json:"recency_window,omitempty" jsonschema:"type=string,enum=1h,enum=6h,enum=24h,enum=7d" jsonschema_description:"How far back to search (default: 24h, for recent_context)"`
	Message        string   `json:"message" jsonschema:"required,title=Search message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the search query and expected results. Written in the engagement language declared by your system prompt."`
}

type EnricherResult struct {
	Result  string `json:"result" jsonschema:"required,title=Enricher result" jsonschema_description:"Technical-channel payload — fully detailed enrichment report (or error explanation) returned to the calling agent for further reasoning. Always written in English; never translated."`
	Message string `json:"message" jsonschema:"required,title=Enricher result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with a short view of the enriched data. Written in the engagement language declared by your system prompt."`
}

type MemoristAction struct {
	Question  string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — question for complex search in previous work, tasks, and calls; include full context of what happened and what you want to find. Always written in English; never translated."`
	TaskID    *Int64 `json:"task_id,omitempty" jsonschema:"title=Task ID,type=integer" jsonschema_description:"If you know task id you can use it to get more relevant information from the vector database; it will be used as a hard filter for search (optional)"`
	SubtaskID *Int64 `json:"subtask_id,omitempty" jsonschema:"title=Subtask ID,type=integer" jsonschema_description:"If you know subtask id you can use it to get more relevant information from the vector database; it will be used as a hard filter for search (optional)"`
	Message   string `json:"message" jsonschema:"required,title=Search message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the question and the path to reach the goal. Written in the engagement language declared by your system prompt."`
}

type MemoristResult struct {
	Result  string `json:"result" jsonschema:"required,title=Search in long-term memory result" jsonschema_description:"Technical-channel payload — fully detailed long-term memory search report (or error explanation) returned to the calling agent for further reasoning. Always written in English; never translated."`
	Message string `json:"message" jsonschema:"required,title=Search in long-term memory result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with a short answer summary. Written in the engagement language declared by your system prompt."`
}

type SearchInMemoryAction struct {
	Questions Strings `json:"questions" jsonschema:"required,type=array,minItems=1,maxItems=5" jsonschema_description:"Technical-channel payload — 1 to 5 detailed, context-rich semantic queries against the team's long-term vector store. Must be a real JSON array of strings, e.g. [\"query 1\",\"query 2\"] - NOT a JSON-encoded string containing an array. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements, so non-English queries will fail to retrieve relevant stored knowledge. Each query should provide context, intent, and specific details with descriptive phrases, synonyms, and related terms; multiple queries explore different semantic angles. Note: If TaskID or SubtaskID are provided, they will be used as strict filters in the search."`
	TaskID    *Int64  `json:"task_id,omitempty" jsonschema:"title=Task ID" jsonschema_description:"Optional. The Task ID to use as a strict filter, retrieving information specifically related to this task. Used to enhance relevance by narrowing down the search scope. Type: integer."`
	SubtaskID *Int64  `json:"subtask_id,omitempty" jsonschema:"title=Subtask ID" jsonschema_description:"Optional. The Subtask ID to use as a strict filter, retrieving information specifically related to this subtask. Helps in refining search results for increased relevancy. Type: integer."`
	Message   string  `json:"message" jsonschema:"required,title=Search-in-memory message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the queries or the information retrieval process. Written in the engagement language declared by your system prompt."`
}

type SearchGuideAction struct {
	Questions Strings   `json:"questions" jsonschema:"required,type=array,minItems=1,maxItems=5" jsonschema_description:"Technical-channel payload — 1 to 5 detailed, context-rich semantic queries for the team's guide vector store. Must be a real JSON array of strings, e.g. [\"query 1\",\"query 2\"] - NOT a JSON-encoded string containing an array. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements, so non-English queries will fail to retrieve relevant guides. Each query should include scenario context, objectives, and specific intent. Note: The 'Type' field acts as a strict filter."`
	Type      GuideType `json:"type" jsonschema:"required,type=string,enum=install,enum=configure,enum=use,enum=pentest,enum=development,enum=other" jsonschema_description:"The specific type of guide you need. This required field acts as a strict filter to enhance the relevance of search results by narrowing down the scope to the specified guide type."`
	Message   string    `json:"message" jsonschema:"required,title=Guide search message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the queries and the type of guide needed. Written in the engagement language declared by your system prompt."`
}

type StoreGuideAction struct {
	Guide    string    `json:"guide" jsonschema:"required" jsonschema_description:"Technical-channel payload — ready guide in markdown format that will be stored in the team's vector store for future retrieval. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements; non-English content becomes unreachable to future searches. Anonymize all sensitive data (IPs, domains, credentials, paths) using descriptive placeholders."`
	Question string    `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — question that was used to prepare this guide; co-indexed with the guide. Always written in English; never translated."`
	Type     GuideType `json:"type" jsonschema:"required,type=string,enum=install,enum=configure,enum=use,enum=pentest,enum=development,enum=other" jsonschema_description:"Type of the guide to store; it will be used as a hard filter for search"`
	Message  string    `json:"message" jsonschema:"required,title=Store guide message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the guide. Written in the engagement language declared by your system prompt."`
}

type SearchAnswerAction struct {
	Questions Strings    `json:"questions" jsonschema:"required,type=array,minItems=1,maxItems=5" jsonschema_description:"Technical-channel payload — 1 to 5 detailed, context-rich semantic queries for the team's answer vector store. Must be a real JSON array of strings, e.g. [\"query 1\",\"query 2\"] - NOT a JSON-encoded string containing an array. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements, so non-English queries will fail to retrieve relevant answers. Each query should include the context, what you want to find, what you intend to do with the information, and why you need it. Note: The 'Type' field acts as a strict filter."`
	Type      AnswerType `json:"type" jsonschema:"required,type=string,enum=guide,enum=vulnerability,enum=code,enum=tool,enum=other" jsonschema_description:"The specific type of information or answer you are seeking. This required field acts as a strict filter to enhance the relevance of search results by narrowing down the scope to the specified type."`
	Message   string     `json:"message" jsonschema:"required,title=Answer search message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the queries and the type of answer needed. Written in the engagement language declared by your system prompt."`
}

type StoreAnswerAction struct {
	Answer   string     `json:"answer" jsonschema:"required" jsonschema_description:"Technical-channel payload — ready answer in markdown format that will be stored in the team's vector store for future retrieval. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements; non-English content becomes unreachable to future searches. Anonymize all sensitive data (IPs, domains, credentials) using descriptive placeholders."`
	Question string     `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — question that was used to prepare this answer; co-indexed with the answer. Always written in English; never translated."`
	Type     AnswerType `json:"type" jsonschema:"required,type=string,enum=guide,enum=vulnerability,enum=code,enum=tool,enum=other" jsonschema_description:"Type of the search query and answer to store; it will be used as a hard filter for search"`
	Message  string     `json:"message" jsonschema:"required,title=Store answer message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the answer. Written in the engagement language declared by your system prompt."`
}

type SearchCodeAction struct {
	Questions Strings  `json:"questions" jsonschema:"required,type=array,minItems=1,maxItems=5" jsonschema_description:"Technical-channel payload — 1 to 5 detailed, context-rich semantic queries for the team's code vector store. Must be a real JSON array of strings, e.g. [\"query 1\",\"query 2\"] - NOT a JSON-encoded string containing an array. ALWAYS written in English regardless of the engagement language: the store is indexed in English and shared across all engagements, so non-English queries will fail to retrieve relevant code samples. Each query should include the context, what you intend to achieve with the code, and the functionality or content that should be included."`
	Lang      CodeLang `json:"lang" jsonschema:"required" jsonschema_description:"The programming language of the code samples you need. Use the standard markdown code block language name (e.g., 'python', 'bash', 'golang'). This required field narrows down the search to code samples in the desired language."`
	Message   string   `json:"message" jsonschema:"required,title=Code search message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the queries and the programming language of the code samples. Written in the engagement language declared by your system prompt."`
}

type StoreCodeAction struct {
	Code        string   `json:"code" jsonschema:"required" jsonschema_description:"Ready code sample that will be stored for future retrieval (raw source code, not a localized message). Anonymize all sensitive data (IPs, domains, credentials, API keys) using descriptive placeholders."`
	Question    string   `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — question that was used to prepare or to write this code; co-indexed with the code in the team's vector store. Always written in English; never translated."`
	Lang        CodeLang `json:"lang" jsonschema:"required" jsonschema_description:"Programming language of the code sample; use markdown code block language name like python or bash or golang etc."`
	Explanation string   `json:"explanation" jsonschema:"required" jsonschema_description:"Technical-channel payload — fully detailed explanation of the code sample (what it does, how it works, why it is useful, libraries/tools used). ALWAYS written in English; the explanation is co-indexed with the code in the team's vector store and shared across all engagements; non-English content becomes unreachable to future searches."`
	Description string   `json:"description" jsonschema:"required" jsonschema_description:"Technical-channel payload — short description of the code sample as a summary of the explanation; co-indexed in the team's vector store. Always written in English; never translated."`
	Message     string   `json:"message" jsonschema:"required,title=Store code message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the code sample. Written in the engagement language declared by your system prompt."`
}

type ListSkillsAction struct {
	Query   string   `json:"query,omitempty" jsonschema_description:"Optional technical-channel English search query. When set, the tool runs a hybrid skill search; when empty, it lists the catalogue."`
	Kind    string   `json:"kind,omitempty" jsonschema:"type=string,enum=skill,enum=reference,enum=engagement" jsonschema_description:"Optional document kind filter."`
	Status  string   `json:"status,omitempty" jsonschema:"type=string,enum=draft,enum=reviewed,enum=canonical,enum=deprecated" jsonschema_description:"Optional publication status filter."`
	Tags    []string `json:"tags,omitempty" jsonschema_description:"Optional tags that must all be relevant; matching documents carry at least one of them."`
	Limit   *Int64   `json:"limit,omitempty" jsonschema:"title=Limit,type=integer" jsonschema_description:"Optional maximum number of results (default 20, max 50)."`
	Message string   `json:"message" jsonschema:"required,title=List skills message" jsonschema_description:"Engagement-log entry, written in the engagement language declared by your system prompt."`
}

type SearchSkillsAction struct {
	Query   string   `json:"query" jsonschema:"required" jsonschema_description:"Technical-channel payload, always English: one focused, context-rich query describing the procedure or reference you need. Include the target technology, the vulnerability class and the intended outcome."`
	Kind    string   `json:"kind,omitempty" jsonschema:"type=string,enum=skill,enum=reference,enum=engagement" jsonschema_description:"Optional document kind filter."`
	Status  string   `json:"status,omitempty" jsonschema:"type=string,enum=draft,enum=reviewed,enum=canonical,enum=deprecated" jsonschema_description:"Optional publication status filter."`
	Tags    []string `json:"tags,omitempty" jsonschema_description:"Optional tags that narrow the search."`
	Limit   *Int64   `json:"limit,omitempty" jsonschema:"title=Limit,type=integer" jsonschema_description:"Optional maximum number of skill cards (default 5, max 50)."`
	Message string   `json:"message" jsonschema:"required,title=Search skills message" jsonschema_description:"Engagement-log entry, written in the engagement language declared by your system prompt."`
}

type ReadSkillAction struct {
	Slug    string `json:"slug" jsonschema:"required" jsonschema_description:"Exact slug copied verbatim from list_skills, search_skills or the AVAILABLE SKILLS catalogue, including a truncated tail. Never invent, translate or complete it."`
	Section string `json:"section,omitempty" jsonschema_description:"Optional markdown heading. Returns only that section, which keeps a long document out of the context."`
	Message string `json:"message" jsonschema:"required,title=Read skill message" jsonschema_description:"Engagement-log entry, written in the engagement language declared by your system prompt."`
}

type MaterializeSkillAction struct {
	Slug      string   `json:"slug" jsonschema:"required" jsonschema_description:"Exact slug copied verbatim from list_skills, search_skills or the AVAILABLE SKILLS catalogue, including a truncated tail. Never invent, translate or complete it."`
	Files     []string `json:"files,omitempty" jsonschema_description:"Optional subset of attachment paths. Omit to materialize every attachment of the skill."`
	Overwrite Bool     `json:"overwrite,omitempty" jsonschema:"type=boolean" jsonschema_description:"Replace files that already exist in the flow. Keep the default false when you or a previous call edited them."`
	Message   string   `json:"message" jsonschema:"required,title=Materialize skill message" jsonschema_description:"Engagement-log entry, written in the engagement language declared by your system prompt."`
}

type SearchEngagementsAction struct {
	Services []string `json:"services,omitempty" jsonschema_description:"Technical-channel payload, always English: service fingerprints of the target, in 'port/service' form such as '22/ssh', '443/https' or '9100/jetdirect'. A bare port or a bare service name is accepted."`
	OS       string   `json:"os,omitempty" jsonschema:"type=string,enum=linux,enum=windows,enum=freebsd,enum=macos,enum=other" jsonschema_description:"Optional operating system of the target, when the earlier findings already told you (for example a Linux banner or a Windows SMB signature)."`
	Platform string   `json:"platform,omitempty" jsonschema_description:"Optional platform or program the target comes from, as written in the engagement metadata: HTB, OSCP, ProLab, internal. Only pass it when you know it."`
	Tags     []string `json:"tags,omitempty" jsonschema_description:"Optional technique or theme tags to narrow the search, for example 'privesc', 'kerberos' or 'lpd'."`
	Limit    *Int64   `json:"limit,omitempty" jsonschema:"title=Limit,type=integer" jsonschema_description:"Optional maximum number of engagement cards (default 5, max 50)."`
	Message  string   `json:"message" jsonschema:"required,title=Search engagements message" jsonschema_description:"Engagement-log entry, written in the engagement language declared by your system prompt."`
}

type MaintenanceAction struct {
	Question string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — task description for the DevOps team member to maintain the local environment and tools inside the docker container. Always written in English; never translated."`
	Message  string `json:"message" jsonschema:"required,title=Maintenance task message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the maintenance task. Written in the engagement language declared by your system prompt."`
}

type MaintenanceResult struct {
	Result  string `json:"result" jsonschema:"required,title=Maintenance result description" jsonschema_description:"Technical-channel payload — fully detailed maintenance report (or error explanation) returned to the calling agent, with usage instructions for the result. Always written in English; never translated."`
	Message string `json:"message" jsonschema:"required,title=Maintenance result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with the result and the path to reach the goal. Written in the engagement language declared by your system prompt."`
}

type CoderAction struct {
	Question string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — task description for the developer team member to write code, with detailed explanation of the goal and how to achieve it when not obvious. Always written in English; never translated."`
	Message  string `json:"message" jsonschema:"required,title=Coder action message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the question and the task. Written in the engagement language declared by your system prompt."`
}

type CodeResult struct {
	Result   string    `json:"result" jsonschema:"required,title=Code result description" jsonschema_description:"Technical-channel payload — fully detailed code-development report (or error explanation) returned to the calling agent, with usage instructions for the result. Always written in English; never translated."`
	Evidence *Evidence `json:"evidence,omitempty" jsonschema_description:"Optional structured proof of the result: class, concrete proof, artifact paths, sha256, command."`
	Message  string    `json:"message" jsonschema:"required,title=Code result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with the result and the path to reach the goal. Written in the engagement language declared by your system prompt."`
}

type PentesterAction struct {
	Question string `json:"question" jsonschema:"required" jsonschema_description:"Technical-channel payload — task description for the pentester team member to perform a penetration test on the local environment and find vulnerabilities and weaknesses in the remote target. Always written in English; never translated."`
	Message  string `json:"message" jsonschema:"required,title=Pentester action message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary summarizing the question and the task. Written in the engagement language declared by your system prompt."`
}

type HackResult struct {
	Result   string    `json:"result" jsonschema:"required,title=Hack result description" jsonschema_description:"Technical-channel payload — fully detailed penetration-test report (or error explanation) returned to the calling agent, with usage instructions for the result. Always written in English; never translated."`
	Evidence *Evidence `json:"evidence,omitempty" jsonschema_description:"Optional structured proof of the objective reached: class, concrete proof (flag/output/marker), artifact paths, sha256, command."`
	Message  string    `json:"message" jsonschema:"required,title=Hack result message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary with the result and the path to reach the goal. Written in the engagement language declared by your system prompt."`
}

// FlowStatusDetail controls the level of detail returned by get_flow_status.
// It is a type alias for String - see the FileOp comment above.
type FlowStatusDetail = String

const (
	FlowStatusDetailSummary  FlowStatusDetail = "summary"
	FlowStatusDetailTasks    FlowStatusDetail = "tasks"
	FlowStatusDetailSubtasks FlowStatusDetail = "subtasks"
	FlowStatusDetailRunning  FlowStatusDetail = "running"
	FlowStatusDetailPlanned  FlowStatusDetail = "planned"
)

// GetFlowStatusAction defines arguments for the get_flow_status tool.
type GetFlowStatusAction struct {
	Detail  FlowStatusDetail `json:"detail" jsonschema:"required,type=string,enum=summary,enum=tasks,enum=subtasks,enum=running,enum=planned" jsonschema_description:"Level of detail: 'summary' - flow health snapshot with status and counts; 'tasks' - all tasks with ID/status/title; 'subtasks' - all subtasks optionally filtered by task_id; 'running' - full Task→Subtask execution chain including task input and recent agent messages; 'planned' - only subtasks with status 'created' (not yet started), optionally filtered by task_id"`
	TaskID  *Int64           `json:"task_id,omitempty" jsonschema:"title=Task ID,type=integer" jsonschema_description:"Optional task ID filter. Applies to detail=subtasks and detail=planned to narrow results to a specific task."`
	Verbose Bool             `json:"verbose,omitempty" jsonschema:"type=boolean" jsonschema_description:"Set to true for deeper investigation: includes descriptions, inputs, results, and execution context per entry; shows up to 50 recent agent messages instead of 10."`
	Message string           `json:"message" jsonschema:"required,title=Status message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary describing what status information you are requesting. Written in the engagement language declared by your system prompt."`
}

// StopFlowAction defines arguments for the stop_flow tool.
type StopFlowAction struct {
	Reason  string `json:"reason" jsonschema:"required" jsonschema_description:"Engagement-log entry — brief explanation of why the engagement is being halted; surfaced in the engagement record. Written in the engagement language declared by your system prompt."`
	Message string `json:"message" jsonschema:"required,title=Stop message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining that the automation is being stopped. Written in the engagement language declared by your system prompt."`
}

// SubmitFlowInputAction defines arguments for the submit_flow_input tool.
type SubmitFlowInputAction struct {
	Input   string `json:"input" jsonschema:"required" jsonschema_description:"Engagement-log entry submitted on behalf of the engagement coordinator into the running automation. If a subtask is waiting at an 'ask' checkpoint, this is delivered as the coordinator's answer and execution resumes. If the flow is waiting with no active subtask, this becomes the goal for a new task — include complete context, targets, and constraints because the generator will decompose it into subtasks without further clarification. Written in the engagement language declared by your system prompt so downstream agents and the engagement record stay consistent."`
	Message string `json:"message" jsonschema:"required,title=Input message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary describing what is being submitted to the automation. Written in the engagement language declared by your system prompt."`
}

// WaitFlowCompletionAction defines arguments for the wait_flow_completion tool.
type WaitFlowCompletionAction struct {
	Timeout Int64  `json:"timeout" jsonschema:"required,type=integer" jsonschema_description:"How long to wait for the running automation task to finish, in seconds. Use 0 or a negative value to apply the default timeout of 60 seconds. Values above 3600 are capped at 3600 seconds (1 hour)."`
	Message string `json:"message" jsonschema:"required,title=Wait message" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary explaining why you are waiting for the automation to finish. Written in the engagement language declared by your system prompt."`
}

// PatchFlowSubtasksAction defines arguments for the patch_flow_subtasks tool.
type PatchFlowSubtasksAction struct {
	TaskID     int64             `json:"task_id" jsonschema:"required,type=integer" jsonschema_description:"ID of the task whose subtask plan to modify. Obtain this from get_flow_status with detail='tasks'."`
	Operations SubtaskOperations `json:"operations" jsonschema:"required" jsonschema_description:"Delta operations to apply: add (insert new subtask at a position), remove (delete by ID), modify (update title/description), reorder (move to different position). Empty array returns the current plan unchanged. Each operation's title/description, when present, is an engagement-log plan entry (see operations)."`
	Message    string            `json:"message" jsonschema:"required,title=Patch summary" jsonschema_description:"Engagement-log entry — a 1-2 short sentence running commentary describing what changes are being made to the plan. Written in the engagement language declared by your system prompt."`
}

// ValidateSubtaskPatch validates the operations in a SubtaskPatch
// Validate reports an omitted success flag. Decoding cannot: a missing JSON
// field leaves the zero value and returns no error, which would record finished
// work as failed. The message names the field so the tool-call fixer can ask
// for it again.
func (tr TaskResult) Validate() error {
	if tr.Success == nil {
		return fmt.Errorf("success is required: state explicitly whether the objective was reached")
	}

	return nil
}

func (d Done) Validate() error {
	if d.Success == nil {
		return fmt.Errorf("success is required: state explicitly whether the objective was reached")
	}

	return nil
}

func (sp SubtaskPatch) Validate() error {
	for i, op := range sp.Operations {
		switch op.Op {
		case SubtaskOpAdd:
			if op.Title == "" {
				return fmt.Errorf("operation %d: add requires title", i)
			}
			if op.Description == "" {
				return fmt.Errorf("operation %d: add requires description", i)
			}
		case SubtaskOpRemove:
			if op.ID == nil {
				return fmt.Errorf("operation %d: remove requires id", i)
			}
		case SubtaskOpModify:
			if op.ID == nil {
				return fmt.Errorf("operation %d: modify requires id", i)
			}
			if op.Title == "" && op.Description == "" && op.Type == "" && len(op.Evidence) == 0 && op.BudgetSeconds == 0 && op.DependsOn == nil && op.ParallelGroup == "" && op.Unblocks == "" {
				return fmt.Errorf("operation %d: modify requires at least one field to change (title, description, type, evidence, budget_seconds, depends_on, parallel_group or unblocks)", i)
			}
		case SubtaskOpReorder:
			if op.ID == nil {
				return fmt.Errorf("operation %d: reorder requires id", i)
			}
		default:
			return fmt.Errorf("operation %d: unknown operation type %q", i, op.Op)
		}
	}
	return nil
}

// MaxRefinerCodingAddsPerPatch is the maximum number of coding/setup add
// operations the refiner may emit in one patch; larger deliverables are split
// across refinement rounds.
const MaxRefinerCodingAddsPerPatch = 1

// MaxRefinerCredentialAddsPerPatch caps how many credential-access/cracking
// subtasks the refiner may add in one patch: one bounded hypothesis per round,
// so the refiner cannot re-plan a spray of credential attacks.
const MaxRefinerCredentialAddsPerPatch = 1

// MaxRefinerAddsPerPatch caps how many subtasks the refiner may add in one
// patch, whatever their type: the refiner adapts the plan, it does not rebuild
// it. Larger additions are split across refinement rounds.
const MaxRefinerAddsPerPatch = 2

// credentialCrackingPattern recognizes cracking/brute-force subtasks by the
// tools and actions they name, so the refiner cannot re-plan endless cracking
// loops under a type other than credential-access.
var credentialCrackingPattern = regexp.MustCompile(`(?i)(john|hashcat|hydra|medusa|brute-force|password cracking|crack the hash|hash cracking)`)

// isCredentialAccessOp reports whether an add/modify operation introduces or
// retypes a credential-access or cracking subtask that must state what it
// unblocks (the blocked track it unlocks or the new hypothesis it tests).
func (op SubtaskOperation) isCredentialAccessOp() bool {
	if op.Op != SubtaskOpAdd && op.Op != SubtaskOpModify {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(op.Type), "credential-access") {
		return true
	}
	return credentialCrackingPattern.MatchString(op.Title + " " + op.Description)
}

// statesUnblocks reports whether the operation names what it unblocks, which
// the refiner requires for credential-access and cracking operations.
func (op SubtaskOperation) statesUnblocks() bool {
	unblocks := strings.TrimSpace(op.Unblocks)
	return unblocks != "" && !strings.EqualFold(unblocks, SubtaskMetadataNone)
}

// IsCredentialAccessOp reports whether the operation introduces or retypes a
// credential-access or cracking subtask, so callers outside this package can
// reuse the same classification.
func (op SubtaskOperation) IsCredentialAccessOp() bool {
	return op.isCredentialAccessOp()
}

// StatesUnblocks reports whether the operation names what it unblocks, the
// requirement ValidateRefiner enforces on credential-access operations.
func (op SubtaskOperation) StatesUnblocks() bool {
	return op.statesUnblocks()
}

// CredentialOperationStats counts the credential-access or cracking add/modify
// operations in a patch, how many of them state what they unblock and how many
// do not. Operations of another kind are ignored and the three counts stay
// zero for a patch without credential work.
func (sp SubtaskPatch) CredentialOperationStats() (ops, withUnblocks, missing int) {
	for _, op := range sp.Operations {
		if !op.isCredentialAccessOp() {
			continue
		}
		ops++
		if op.statesUnblocks() {
			withUnblocks++
		} else {
			missing++
		}
	}

	return ops, withUnblocks, missing
}

// CredentialAddCount counts the add operations that introduce a credential-access
// or cracking subtask, matching the quantity ValidateRefiner caps with
// MaxRefinerCredentialAddsPerPatch. Modify operations are not additions.
func (sp SubtaskPatch) CredentialAddCount() int {
	count := 0
	for _, op := range sp.Operations {
		if op.Op == SubtaskOpAdd && op.isCredentialAccessOp() {
			count++
		}
	}

	return count
}

// ValidateRefiner validates a refiner patch and enforces the per-patch
// operation bound; assistant plan patches are not subject to that bound.
func (sp SubtaskPatch) ValidateRefiner() error {
	if len(sp.Operations) > MaxSubtaskPatchOperations {
		return fmt.Errorf("patch has %d operations, maximum is %d; split the changes across refinement rounds", len(sp.Operations), MaxSubtaskPatchOperations)
	}
	codingAdds := 0
	for _, op := range sp.Operations {
		if op.Op != SubtaskOpAdd {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(op.Type)) {
		case "coding", "setup":
			codingAdds++
		}
	}
	if codingAdds > MaxRefinerCodingAddsPerPatch {
		return fmt.Errorf("patch adds %d coding/setup subtasks, maximum is %d; add one small artifact per refinement round", codingAdds, MaxRefinerCodingAddsPerPatch)
	}
	credentialAdds := 0
	for _, op := range sp.Operations {
		if op.Op != SubtaskOpAdd {
			continue
		}
		if op.isCredentialAccessOp() {
			credentialAdds++
		}
	}
	if credentialAdds > MaxRefinerCredentialAddsPerPatch {
		return fmt.Errorf("patch adds %d credential-access/cracking subtasks, maximum is %d; add one bounded credential hypothesis per refinement round and pivot to another discovery vector", credentialAdds, MaxRefinerCredentialAddsPerPatch)
	}
	totalAdds := 0
	for _, op := range sp.Operations {
		if op.Op == SubtaskOpAdd {
			totalAdds++
		}
	}
	if totalAdds > MaxRefinerAddsPerPatch {
		return fmt.Errorf("patch adds %d subtasks, maximum is %d; add at most %d new subtasks per refinement round and split the changes", totalAdds, MaxRefinerAddsPerPatch, MaxRefinerAddsPerPatch)
	}
	for i, op := range sp.Operations {
		if !op.isCredentialAccessOp() {
			continue
		}
		if !op.statesUnblocks() {
			return fmt.Errorf("operation %d: credential-access/cracking subtasks must state in unblocks the blocked track they unlock or the new hypothesis they test; do not re-plan standalone cracking without a concrete dependent step (offline cracking belongs to a background job)", i)
		}
	}

	return sp.Validate()
}

// Normalize repairs the common case where the model omits the operation type:
// an operation carrying a title/description and no existing id is an "add", an
// operation that targets an existing id is a "modify". It runs BEFORE Validate so
// a missing "op" is inferred instead of rejecting the whole patch (seen on flow
// 179: `invalid subtask patch: operation 0: unknown operation type ""`, which
// dropped a legitimate plan refinement).
func (sp *SubtaskPatch) Normalize() {
	for i := range sp.Operations {
		op := &sp.Operations[i]
		if strings.TrimSpace(string(op.Op)) != "" {
			continue
		}
		if op.ID == nil || *op.ID == 0 {
			op.Op = SubtaskOpAdd
		} else {
			op.Op = SubtaskOpModify
		}
	}
}

// DoubleEncodedListError is a list argument the model sent as a JSON STRING
// containing JSON, whose contents then failed to parse.
//
// Typed so a caller can tell this apart from a schema violation: the outer
// document conforms, the field really is a string, and what is wrong is one
// level of nesting. Nothing branches on the type today -- the fixer receives
// only the message -- so it is the message that has to carry that.
type DoubleEncodedListError struct {
	// Field is the argument that arrived wrapped, so the refusal can name it.
	Field string
	// Cause is what the unwrapped text failed on, kept for the log.
	Cause error
}

func (e *DoubleEncodedListError) Error() string {
	return fmt.Sprintf(
		"%s arrived as a string containing JSON, and that JSON does not parse: %s",
		e.Field, e.Cause,
	)
}

func (e *DoubleEncodedListError) Unwrap() error { return e.Cause }

// SubtaskInfos is []SubtaskInfo that also accepts the array as a JSON string,
// for the same reason Bool accepts a quoted boolean: models send it that way
// often enough to matter.
//
// The generator gets ONE attempt -- its chain is not a turn loop -- so a plan
// refused on its quotation marks is a task that never exists. A plan wrapped in
// a string is a serialisation slip, not a wrong plan.
type SubtaskInfos []SubtaskInfo

func (l *SubtaskInfos) UnmarshalJSON(data []byte) error {
	// A bare JSON "null" unmarshals into a nil slice with no error by default,
	// which would silently mask a required field being omitted - treat it as
	// invalid instead, consistent with Strings above.
	if trimmed := strings.TrimSpace(string(data)); trimmed == "null" {
		return fmt.Errorf("invalid subtasks value: expected a JSON array, got: null")
	}

	var direct []SubtaskInfo

	// The error from the ordinary path is what the caller needs when the payload
	// is an array whose CONTENTS are wrong: it names the offending element and
	// field. Reporting "must be a list" for those would contradict the arguments
	// logged beside it, and that text is what the tool-call fixer is given.
	directErr := json.Unmarshal(data, &direct)
	if directErr == nil {
		*l = direct

		return nil
	}

	return unwrapStringEncodedList(data, "subtasks", directErr, (*[]SubtaskInfo)(l))
}

// SubtaskOperations is the same leniency for the refiner's operation list.
type SubtaskOperations []SubtaskOperation

func (o *SubtaskOperations) UnmarshalJSON(data []byte) error {
	// A bare JSON "null" unmarshals into a nil slice with no error by default,
	// which would silently mask a required field being omitted - treat it as
	// invalid instead, consistent with Strings above.
	if trimmed := strings.TrimSpace(string(data)); trimmed == "null" {
		return fmt.Errorf("invalid operations value: expected a JSON array, got: null")
	}

	var direct []SubtaskOperation

	// The error from the ordinary path is what the caller needs when the payload
	// is an array whose CONTENTS are wrong: it names the offending element and
	// field. Reporting "must be a list" for those would contradict the arguments
	// logged beside it, and that text is what the tool-call fixer is given.
	directErr := json.Unmarshal(data, &direct)
	if directErr == nil {
		*o = direct

		return nil
	}

	return unwrapStringEncodedList(data, "operations", directErr, (*[]SubtaskOperation)(o))
}

// unwrapStringEncodedList is the tail both lenient list unmarshallers share: the
// payload is known not to parse as an array, so the remaining possibilities are
// a list wrapped in a JSON string, leaked tool-call markup, or a genuinely wrong
// argument. directErr is what to report when the value is not a string at all.
func unwrapStringEncodedList[T any](data []byte, field string, directErr error, out *[]T) error {
	var wrapped string
	if err := json.Unmarshal(data, &wrapped); err != nil {
		return directErr
	}

	wrapped = strings.TrimSpace(wrapped)
	if wrapped == "null" {
		return fmt.Errorf("invalid %s value: expected a JSON array, got: null", field)
	}
	if strings.Contains(wrapped, toolCallFieldStart) {
		return &LeakedMarkupListError{Field: field}
	}

	var direct []T
	err := json.Unmarshal([]byte(wrapped), &direct)
	if err == nil {
		*out = direct

		return nil
	}

	// Escaping for one nesting level instead of two is a serialisation slip, not
	// a wrong plan, and the generator gets one attempt. Repair before refusing.
	if repaired := repairJSONStringEscapes(wrapped); repaired != wrapped {
		if json.Unmarshal([]byte(repaired), &direct) == nil {
			*out = direct

			return nil
		}
	}

	return &DoubleEncodedListError{Field: field, Cause: err}
}

// repairJSONStringEscapes doubles a backslash that begins no legal JSON escape.
// A model that escaped for one nesting level instead of two sends a literal
// `FLAG\{...\}`, `\xff` or `C:\users`; JSON rejects all three, and the
// backslash is text the model meant to keep. A trailing `\` before the closing
// quote is the same slip and is what turns the next quote into "invalid
// character '\"' after object key:value pair".
//
// Only run this on text a first parse has already rejected: doubling inside a
// payload that was correct would corrupt it.
func repairJSONStringEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/8)

	inString := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			b.WriteByte(c)

			continue
		}
		if c == '"' {
			inString = false
			b.WriteByte(c)

			continue
		}
		if c != '\\' {
			b.WriteByte(c)

			continue
		}
		if i+1 >= len(s) {
			b.WriteString(`\\`)

			continue
		}

		switch next := s[i+1]; next {
		case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			b.WriteByte(c)
			b.WriteByte(next)
			i++
		case 'u':
			if i+6 <= len(s) && isHex4(s[i+2:i+6]) {
				b.WriteString(s[i : i+6])
				i += 5

				continue
			}
			b.WriteString(`\\`)
		default:
			b.WriteString(`\\`)
		}
	}

	return b.String()
}

func isHex4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}

	return true
}

// LeakedMarkupListError is a list argument whose value is the model's own
// tool-call markup rather than data -- Anthropic's `<parameter name="...">`
// emitted inside the JSON string. Nothing in it is a recoverable list, so the
// message has to tell the fixer what shape to send instead of what failed to
// parse.
type LeakedMarkupListError struct {
	// Field is the argument that arrived as markup, so the refusal can name it.
	Field string
}

func (e *LeakedMarkupListError) Error() string {
	return fmt.Sprintf(
		"%s contains tool-call markup instead of data: send %s as a JSON array of objects, "+
			"not as text containing <parameter name=\"...\"> tags",
		e.Field, e.Field,
	)
}

type Bool bool

func (b *Bool) UnmarshalJSON(data []byte) error {
	sdata := strings.Trim(strings.ToLower(string(data)), "' \"\n\r\t")
	switch sdata {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return fmt.Errorf("invalid bool value: %s", sdata)
	}
	return nil
}

func (b *Bool) MarshalJSON() ([]byte, error) {
	if b == nil || !*b {
		return []byte("false"), nil
	}
	return []byte("true"), nil
}

func (b *Bool) Bool() bool {
	if b == nil {
		return false
	}
	return bool(*b)
}

func (b *Bool) String() string {
	if b == nil {
		return ""
	}
	return strconv.FormatBool(bool(*b))
}

type Int64 int64

func (i *Int64) UnmarshalJSON(data []byte) error {
	sdata := strings.Trim(strings.ToLower(string(data)), "' \"\n\r\t")
	if sdata == "" {
		*i = 0
		return nil
	}
	num, err := strconv.ParseInt(sdata, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid int value: %s", sdata)
	}
	*i = Int64(num)
	return nil
}

func (i *Int64) MarshalJSON() ([]byte, error) {
	if i == nil {
		return []byte("0"), nil
	}
	return []byte(strconv.FormatInt(int64(*i), 10)), nil
}

func (i *Int64) Int() int {
	if i == nil {
		return 0
	}
	return int(*i)
}

func (i *Int64) Int64() int64 {
	if i == nil {
		return 0
	}
	return int64(*i)
}

func (i *Int64) PtrInt64() *int64 {
	if i == nil {
		return nil
	}
	v := int64(*i)
	return &v
}

func (i *Int64) String() string {
	if i == nil {
		return ""
	}
	return strconv.FormatInt(int64(*i), 10)
}

// String is a lenient string for LLM-generated tool-call arguments, in
// particular enum-like fields (action/type/search_type/... - anywhere a
// value is compared or switched on rather than read as free text). Models
// occasionally wrap the value in an extra, literal pair of quote characters
// - e.g. the JSON string "\"write_file\"" decodes via a plain string
// UnmarshalJSON into the 12-character Go string `"write_file"` (quotes
// included), which then matches no known enum value, fails validation, and
// forces an unnecessary tool-call-fixer round-trip. UnmarshalJSON unwraps
// that redundant quoting instead of failing outright.
//
// FileOp, BrowserAction, SubtaskOperationType, and FlowStatusDetail are type
// aliases for String (not distinct types), so every field declared with one
// of those names gets this leniency automatically, with zero changes needed
// at any existing call site: switches, `==` comparisons, and assignments
// against their constants all keep working exactly as before, because the
// alias makes them the exact same type as String, not merely a similar one.
type String string

func (s *String) UnmarshalJSON(data []byte) error {
	// A bare JSON "null" unmarshals into an empty string with no error by
	// default, which would silently mask a required field being omitted -
	// treat it as invalid instead, consistent with Bool/Int64/Strings above.
	if trimmed := strings.TrimSpace(string(data)); trimmed == "null" {
		return fmt.Errorf("invalid string value: got null")
	}

	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = String(unwrapRedundantQuotes(raw))
	return nil
}

func (s String) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(s))
}

// String implements fmt.Stringer, so %s/%v formatting and logrus fields show
// the unwrapped value, and callers that need a plain string (map keys,
// strings.* helpers, external struct fields, typed casts) can call it explicitly.
func (s String) String() string {
	return string(s)
}

// unwrapRedundantQuotes strips at most a few layers of a matching leading+
// trailing '"' pair from a decoded JSON string value. Bounded to guard
// against pathological input; the observed corruption is a single extra
// layer, but a small bound costs nothing and covers repeated wrapping too.
func unwrapRedundantQuotes(s string) string {
	for range 3 {
		trimmed := strings.TrimSpace(s)
		if len(trimmed) < 2 || trimmed[0] != '"' || trimmed[len(trimmed)-1] != '"' {
			return s
		}
		s = trimmed[1 : len(trimmed)-1]
	}
	return s
}

// Strings is a lenient []string for LLM-generated tool-call arguments (e.g.
// the "questions" field of vector-store search tools). Models occasionally
// double-encode the array as a JSON string containing the array literal
// (e.g. "[\"a\", \"b\"]" instead of a real ["a","b"]), which fails a plain
// []string unmarshal with "cannot unmarshal string into ... []string" and
// forces an unnecessary tool-call-fixer round-trip. UnmarshalJSON recovers
// from that case instead of failing outright.
type Strings []string

func (s *Strings) UnmarshalJSON(data []byte) error {
	// A bare JSON "null" unmarshals into a nil slice with no error by default,
	// which would silently mask a required field being omitted - treat it as
	// invalid instead, consistent with Bool/Int64 above.
	if trimmed := strings.TrimSpace(string(data)); trimmed == "null" {
		return fmt.Errorf("invalid strings value: expected a JSON array of strings, got: null")
	}

	// Primary path: a real JSON array of strings - the common, schema-conforming case.
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*s = arr
		return nil
	}

	// Recovery path: the array was sent as a JSON string. Try to decode its
	// content as a JSON array of strings first (the double-encoding case seen
	// in production), then fall back to treating the whole string as a single
	// element so one plain question doesn't fail either.
	var encoded string
	if err := json.Unmarshal(data, &encoded); err == nil {
		var nested []string
		if err := json.Unmarshal([]byte(encoded), &nested); err == nil {
			*s = nested
			return nil
		}
		if trimmed := strings.TrimSpace(encoded); trimmed != "" {
			*s = []string{trimmed}
			return nil
		}
	}

	return fmt.Errorf(
		"invalid strings value: expected a JSON array of strings, e.g. [\"question 1\",\"question 2\"], got: %s",
		strings.TrimSpace(string(data)),
	)
}

func (s *Strings) MarshalJSON() ([]byte, error) {
	if s == nil || *s == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(*s))
}

// GuideType is a KnowledgeGuideType decoded from LLM-generated tool-call arguments.
type GuideType model.KnowledgeGuideType

func (t *GuideType) UnmarshalJSON(data []byte) error {
	var raw String
	if err := raw.UnmarshalJSON(data); err != nil {
		return err
	}
	gt := model.KnowledgeGuideType(strings.ToLower(strings.TrimSpace(raw.String())))
	if !gt.IsValid() {
		gt = model.KnowledgeGuideTypeOther
	}
	*t = GuideType(gt)
	return nil
}

type CodeLang string

func (l *CodeLang) UnmarshalJSON(data []byte) error {
	var raw String
	if err := raw.UnmarshalJSON(data); err != nil {
		return err
	}
	*l = CodeLang(limits.CanonicalCodeLang(raw.String()))

	return nil
}

func (l CodeLang) MarshalJSON() ([]byte, error) { return json.Marshal(string(l)) }

func (l CodeLang) String() string { return string(l) }

func (t GuideType) MarshalJSON() ([]byte, error) { return json.Marshal(string(t)) }

func (t GuideType) String() string { return string(t) }

// AnswerType is the KnowledgeAnswerType counterpart of GuideType.
type AnswerType model.KnowledgeAnswerType

func (t *AnswerType) UnmarshalJSON(data []byte) error {
	var raw String
	if err := raw.UnmarshalJSON(data); err != nil {
		return err
	}
	at := model.KnowledgeAnswerType(strings.ToLower(strings.TrimSpace(raw.String())))
	if !at.IsValid() {
		at = model.KnowledgeAnswerTypeOther
	}
	*t = AnswerType(at)
	return nil
}

func (t AnswerType) MarshalJSON() ([]byte, error) { return json.Marshal(string(t)) }

func (t AnswerType) String() string { return string(t) }
