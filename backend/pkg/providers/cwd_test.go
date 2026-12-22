package providers

import (
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/docker"

	"github.com/stretchr/testify/assert"
)

func TestFlowProvider_CwdFor_IsolatesBySubtaskWhenEnabled(t *testing.T) {
	t.Parallel()

	fp := &flowProvider{cfg: &config.Config{SubtaskWorkspaceIsolation: true}}
	id := int64(7)
	assert.Equal(t, docker.SubtaskWorkspacePath(id), fp.cwdFor(&id))
	assert.Equal(t, "/work/subtasks/7", fp.cwdFor(&id))
	assert.Equal(t, docker.WorkFolderPathInContainer, fp.cwdFor(nil))

	fp.cfg.SubtaskWorkspaceIsolation = false
	assert.Equal(t, docker.WorkFolderPathInContainer, fp.cwdFor(&id))
}
