package providers

import (
	"testing"

	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
)

func TestGraphitiFilter_KeepsOnlyTargetFacingAgents(t *testing.T) {
	t.Parallel()

	kept := []pconfig.ProviderOptionsType{
		pconfig.OptionsTypePrimaryAgent,
		pconfig.OptionsTypePentester,
		pconfig.OptionsTypeCoder,
		pconfig.OptionsTypeInstaller,
		pconfig.OptionsTypeAssistant,
	}
	for _, agent := range kept {
		assert.True(t, shouldStoreAgentToGraphiti(agent), "%s should be stored", agent)
	}

	skipped := []pconfig.ProviderOptionsType{
		pconfig.OptionsTypeEnricher,
		pconfig.OptionsTypeAdviser,
		pconfig.OptionsTypeSimple,
		pconfig.OptionsTypeSimpleJSON,
		pconfig.OptionsTypeSearcher,
		pconfig.OptionsTypeRefiner,
		pconfig.OptionsTypeReflector,
		pconfig.OptionsTypeGenerator,
	}
	for _, agent := range skipped {
		assert.False(t, shouldStoreAgentToGraphiti(agent), "%s should be skipped", agent)
	}
}

func TestGraphitiFilter_SkipsMetaTools(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		tools.AdviceToolName,
		tools.SearchInMemoryToolName,
		tools.GraphitiSearchToolName,
		tools.SearchGuideToolName,
		tools.StoreGuideToolName,
		tools.SearchEngagementsToolName,
		tools.ListSkillsToolName,
		tools.SearchSkillsToolName,
		tools.ReadSkillToolName,
		tools.MaterializeSkillToolName,
	} {
		assert.True(t, isMetaToolForGraphiti(name), "%s is meta work", name)
	}

	assert.False(t, isMetaToolForGraphiti(tools.TerminalToolName))
	assert.False(t, isMetaToolForGraphiti(tools.FileToolName))
	assert.False(t, isMetaToolForGraphiti(tools.HackResultToolName))
}
