package providers

import (
	"encoding/json"
	"strconv"

	"pentagi/pkg/cast"
	"pentagi/pkg/tools"

	"github.com/vxcontrol/langchaingo/llms"
)

// closureState is the closure verification state of one subtask. It survives
// across the chains of the subtask so a second chain does not forget the close
// signals, critic verdicts and rejections of the first one.
type closureState struct {
	CloseSignals    int
	AbortSignals    int
	LastFingerprint string
	IdleCalls       int
	CriticConfirmed bool
	CriticCalls     int
	LastRejection   string
}

func closureStateKey(taskID, subtaskID *int64) string {
	if subtaskID != nil {
		return "subtask-" + strconv.FormatInt(*subtaskID, 10)
	}
	if taskID != nil {
		return "task-" + strconv.FormatInt(*taskID, 10)
	}

	return "flow"
}

func (cd *closureDetector) snapshotState() closureState {
	return closureState{
		CloseSignals:    cd.closeSignals,
		AbortSignals:    cd.abortSignals,
		LastFingerprint: cd.lastFingerprint,
		IdleCalls:       cd.idleCalls,
		CriticConfirmed: cd.criticConfirmed,
		CriticCalls:     cd.criticCalls,
		LastRejection:   cd.lastRejection,
	}
}

func (cd *closureDetector) restoreState(state closureState) {
	cd.closeSignals = state.CloseSignals
	cd.abortSignals = state.AbortSignals
	cd.lastFingerprint = state.LastFingerprint
	cd.idleCalls = state.IdleCalls
	cd.criticConfirmed = state.CriticConfirmed
	cd.criticCalls = state.CriticCalls
	cd.lastRejection = state.LastRejection
}

func (cd *closureDetector) persistState() {
	if cd.onChange != nil {
		cd.onChange(cd.snapshotState())
	}
}

func (fp *flowProvider) loadClosureState(key string) closureState {
	fp.closureMx.Lock()
	defer fp.closureMx.Unlock()

	if fp.closureStates == nil {
		return closureState{}
	}

	return fp.closureStates[key]
}

func (fp *flowProvider) saveClosureState(key string, state closureState) {
	fp.closureMx.Lock()
	defer fp.closureMx.Unlock()

	if fp.closureStates == nil {
		fp.closureStates = make(map[string]closureState)
	}
	fp.closureStates[key] = state
}

// solidEvidenceFromChain returns the most recent structured evidence carried by
// a closing tool call (done, hack_result or code_result), when that evidence is
// solid enough to accept the closure without an LLM critic.
func solidEvidenceFromChain(chain []llms.MessageContent) (*tools.Evidence, bool) {
	ast, err := cast.NewChainAST(chain, true)
	if err != nil || len(ast.Sections) == 0 {
		return nil, false
	}

	for sidx := len(ast.Sections) - 1; sidx >= 0; sidx-- {
		section := ast.Sections[sidx]
		for bidx := len(section.Body) - 1; bidx >= 0; bidx-- {
			pair := section.Body[bidx]
			if pair.AIMessage == nil {
				continue
			}
			for pidx := len(pair.AIMessage.Parts) - 1; pidx >= 0; pidx-- {
				call, ok := pair.AIMessage.Parts[pidx].(llms.ToolCall)
				if !ok || call.FunctionCall == nil {
					continue
				}
				switch call.FunctionCall.Name {
				case tools.FinalyToolName, tools.HackResultToolName, tools.CodeResultToolName:
				default:
					continue
				}
				var closing struct {
					Evidence *tools.Evidence `json:"evidence"`
				}
				if err := json.Unmarshal([]byte(call.FunctionCall.Arguments), &closing); err != nil {
					continue
				}
				if closing.Evidence.Solid() {
					return closing.Evidence, true
				}
			}
		}
	}

	return nil, false
}
