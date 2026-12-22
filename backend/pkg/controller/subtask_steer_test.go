package controller

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type steerRecordingSubtask struct {
	SubtaskWorker

	completed bool
	waiting   bool
	steers    []string
}

func (s *steerRecordingSubtask) GetSubtaskID() int64 { return 5 }
func (s *steerRecordingSubtask) IsCompleted() bool   { return s.completed }
func (s *steerRecordingSubtask) IsWaiting() bool     { return s.waiting }

func (s *steerRecordingSubtask) Steer(_ context.Context, input string) error {
	s.steers = append(s.steers, input)

	return nil
}

func (s *steerRecordingSubtask) DrainSteers() []string { return nil }

type steerSubtaskController struct {
	subtasks []SubtaskWorker
}

func (c steerSubtaskController) LoadSubtasks(context.Context, int64, TaskUpdater) error {
	return nil
}
func (c steerSubtaskController) GenerateSubtasks(context.Context) error { return nil }
func (c steerSubtaskController) RefineSubtasks(context.Context) error   { return nil }
func (c steerSubtaskController) PopSubtask(context.Context, TaskUpdater) (SubtaskWorker, error) {
	return nil, nil
}
func (c steerSubtaskController) PopSubtaskGroup(ctx context.Context, updater TaskUpdater, limit int) ([]SubtaskWorker, error) {
	st, err := c.PopSubtask(ctx, updater)
	if err != nil || st == nil {
		return nil, err
	}

	return []SubtaskWorker{st}, nil
}
func (c steerSubtaskController) ListSubtasks(context.Context) []SubtaskWorker {
	return c.subtasks
}
func (c steerSubtaskController) GetSubtask(context.Context, int64) (SubtaskWorker, error) {
	return nil, nil
}
func (c steerSubtaskController) InvalidateSubtasks([]int64) {}

func TestTaskWorker_Steer_HandsTheMessageToTheRunningSubtask(t *testing.T) {
	t.Parallel()

	sub := &steerRecordingSubtask{}
	tw := &taskWorker{
		mx:      &sync.RWMutex{},
		stc:     steerSubtaskController{subtasks: []SubtaskWorker{sub}},
		taskCtx: &TaskContext{TaskID: 42},
	}

	require.NoError(t, tw.Steer(context.Background(), "focus on A15"))
	assert.Equal(t, []string{"focus on A15"}, sub.steers)
}

func TestTaskWorker_Steer_ReachesARunningSubtaskEvenWhenTheTaskIsWaiting(t *testing.T) {
	t.Parallel()

	sub := &steerRecordingSubtask{}
	tw := &taskWorker{
		mx:      &sync.RWMutex{},
		stc:     steerSubtaskController{subtasks: []SubtaskWorker{sub}},
		taskCtx: &TaskContext{TaskID: 42},
		waiting: true,
	}

	require.NoError(t, tw.Steer(context.Background(), "keep going on the current subtask"))
	assert.Equal(t, []string{"keep going on the current subtask"}, sub.steers)
}

func TestTaskWorker_Steer_BroadcastsToAllRunningSubtasks(t *testing.T) {
	t.Parallel()

	runningA := &steerRecordingSubtask{}
	runningB := &steerRecordingSubtask{}
	completed := &steerRecordingSubtask{completed: true}
	waiting := &steerRecordingSubtask{waiting: true}
	tw := &taskWorker{
		mx:      &sync.RWMutex{},
		stc:     steerSubtaskController{subtasks: []SubtaskWorker{runningA, completed, waiting, runningB}},
		taskCtx: &TaskContext{TaskID: 42},
	}

	require.NoError(t, tw.Steer(context.Background(), "pivot to the second host"))
	assert.Equal(t, []string{"pivot to the second host"}, runningA.steers)
	assert.Equal(t, []string{"pivot to the second host"}, runningB.steers)
	assert.Empty(t, completed.steers)
	assert.Empty(t, waiting.steers)
}

type notesRecordingSubtask struct {
	SubtaskWorker

	id      int64
	chainID int64
}

func (s *notesRecordingSubtask) GetSubtaskID() int64  { return s.id }
func (s *notesRecordingSubtask) GetMsgChainID() int64 { return s.chainID }
func (s *notesRecordingSubtask) IsCompleted() bool    { return false }
func (s *notesRecordingSubtask) IsWaiting() bool      { return false }

func TestTaskWorker_DeliverNotes_ReachesEverySubtaskOfTheBatch(t *testing.T) {
	t.Parallel()

	prv := &agentFakeProvider{chains: map[int64][]string{}}
	a := &notesRecordingSubtask{id: 1, chainID: 101}
	b := &notesRecordingSubtask{id: 2, chainID: 102}
	tw := &taskWorker{
		mx:      &sync.RWMutex{},
		notes:   []string{"the host is 10.0.0.5"},
		taskCtx: &TaskContext{TaskID: 42, FlowContext: FlowContext{Provider: prv}},
	}

	require.NoError(t, tw.deliverNotes(context.Background(), []SubtaskWorker{a, b}))
	_, chains := prv.recordedRun()
	assert.Equal(t, []string{"the host is 10.0.0.5"}, chains[101])
	assert.Equal(t, []string{"the host is 10.0.0.5"}, chains[102])
	assert.Nil(t, tw.notes, "notes are delivered once")
}

func TestTaskWorker_Steer_QueuesBetweenSubtasks(t *testing.T) {
	t.Parallel()

	tw := &taskWorker{
		mx:      &sync.RWMutex{},
		stc:     steerSubtaskController{},
		taskCtx: &TaskContext{TaskID: 42},
	}

	require.NoError(t, tw.Steer(context.Background(), "wait for the next block"))
	assert.Equal(t, []string{"wait for the next block"}, tw.drainPendingSteers())
	assert.Nil(t, tw.drainPendingSteers())
}

func TestSubtaskWorker_Steer_QueuesForTheNextIteration(t *testing.T) {
	t.Parallel()

	stw := &subtaskWorker{
		mx:         &sync.RWMutex{},
		subtaskCtx: &SubtaskContext{SubtaskID: 9},
		steerCh:    make(chan string, 1),
	}

	require.NoError(t, stw.Steer(context.Background(), "change the plan"))

	select {
	case got := <-stw.steerCh:
		assert.Equal(t, "change the plan", got)
	default:
		t.Fatal("the steer was not queued for the next iteration")
	}
}

func TestSubtaskWorker_Steer_RefusesACompletedSubtask(t *testing.T) {
	t.Parallel()

	stw := &subtaskWorker{
		mx:         &sync.RWMutex{},
		subtaskCtx: &SubtaskContext{SubtaskID: 9},
		steerCh:    make(chan string, 1),
		completed:  true,
	}

	require.Error(t, stw.Steer(context.Background(), "too late"))
}
