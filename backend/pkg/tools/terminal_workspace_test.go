package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type workspaceRecordingDocker struct {
	*fakeDockerClient
	execs []client.ExecCreateOptions
}

func (d *workspaceRecordingDocker) ContainerExecCreate(
	ctx context.Context, name string, options client.ExecCreateOptions,
) (client.ExecCreateResult, error) {
	d.execs = append(d.execs, options)

	return d.fakeDockerClient.ContainerExecCreate(ctx, name, options)
}

func TestTerminal_ExecCommand_IsolatesTheSubtaskWorkspaceWhenEnabled(t *testing.T) {
	id := int64(42)
	dc := &workspaceRecordingDocker{fakeDockerClient: &fakeDockerClient{isRunning: true}}
	term := terminalFor(dc, &recordingTermLog{})
	term.subtaskID = &id
	term.defaultExecTimeout = 30 * time.Second
	term.workspaceIsolation = true

	_, err := term.ExecCommand(context.Background(), "", "id", false, "", 0)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(dc.execs), 2)

	mkdir := strings.Join(dc.execs[0].Cmd, " ")
	assert.Contains(t, mkdir, "mkdir -p")
	assert.Contains(t, mkdir, "/work/subtasks/42")
	assert.Equal(t, "/work", dc.execs[0].WorkingDir)
	assert.Equal(t, "/work/subtasks/42", dc.execs[len(dc.execs)-1].WorkingDir)

	before := len(dc.execs)
	_, err = term.ExecCommand(context.Background(), "", "id", false, "", 0)
	require.NoError(t, err)
	assert.Equal(t, before+1, len(dc.execs), "the workspace is created once per terminal")
}

func TestTerminal_ExecCommand_KeepsSharedWorkWithoutIsolation(t *testing.T) {
	id := int64(42)
	dc := &workspaceRecordingDocker{fakeDockerClient: &fakeDockerClient{isRunning: true}}
	term := terminalFor(dc, &recordingTermLog{})
	term.subtaskID = &id
	term.defaultExecTimeout = 30 * time.Second

	_, err := term.ExecCommand(context.Background(), "", "id", false, "", 0)
	require.NoError(t, err)
	require.Len(t, dc.execs, 1)
	assert.Equal(t, "/work", dc.execs[0].WorkingDir)
}
