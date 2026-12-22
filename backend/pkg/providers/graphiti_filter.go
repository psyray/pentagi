package providers

import (
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/tools"
)

// shouldStoreAgentToGraphiti reports whether an agent's work belongs in the
// temporal knowledge graph. Only target-facing workers are kept: harness
// agents (planner/refiner/reflector), meta agents (adviser, enricher) and
// auxiliary specialists (searcher, memorist, reporter, summarizer) produced
// the bulk of the ingestion backlog without adding target evidence.
func shouldStoreAgentToGraphiti(agentType pconfig.ProviderOptionsType) bool {
	switch agentType {
	case pconfig.OptionsTypePrimaryAgent,
		pconfig.OptionsTypePentester,
		pconfig.OptionsTypeCoder,
		pconfig.OptionsTypeInstaller,
		pconfig.OptionsTypeAssistant:
		return true
	default:
		return false
	}
}

// isMetaToolForGraphiti reports whether a tool call is meta work rather than
// target action. Storing memory/knowledge/advice queries makes the graph ingest
// its own retrieval questions instead of the findings.
func isMetaToolForGraphiti(name string) bool {
	switch name {
	case tools.AdviceToolName,
		tools.SearchInMemoryToolName,
		tools.GraphitiSearchToolName,
		tools.SearchGuideToolName,
		tools.StoreGuideToolName,
		tools.SearchEngagementsToolName,
		tools.ListSkillsToolName,
		tools.SearchSkillsToolName,
		tools.ReadSkillToolName,
		tools.MaterializeSkillToolName:
		return true
	default:
		return false
	}
}
