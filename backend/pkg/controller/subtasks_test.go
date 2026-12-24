package controller

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/providers"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func numberedPlan(n int) []tools.SubtaskInfo {
	plan := make([]tools.SubtaskInfo, n)
	for i := range plan {
		plan[i] = tools.SubtaskInfo{Title: fmt.Sprintf("step %d", i+1), Description: "do it"}
	}

	return plan
}

func subtaskTitles(subtasks []database.Subtask, status database.SubtaskStatus) []string {
	var titles []string
	for _, subtask := range subtasks {
		if subtask.Status == status {
			titles = append(titles, subtask.Title)
		}
	}

	return titles
}

func TestSubtasks_GenerateSubtasks_ResolvesPositionDependencies(t *testing.T) {
	var old, mid int64 = 7300, 7301
	q := &generatorFakeQuerier{nextSubtaskID: old}
	plan := []tools.SubtaskInfo{
		{Title: "step 1", Description: "do it"},
		{Title: "step 2", Description: "do it", DependsOn: []int64{1}},
		{Title: "step 3", Description: "do it", DependsOn: []int64{2, 99}},
	}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: generatorFakeProvider{plan: plan}},
	})

	require.NoError(t, stc.GenerateSubtasks(context.Background()))
	require.Len(t, q.subtasks, 3)
	assert.Equal(t, []int64{old}, q.subtasks[1].DependsOn, "position 1 becomes the first real ID")
	assert.Equal(t, []int64{mid}, q.subtasks[2].DependsOn, "position 2 becomes the second real ID; 99 is dropped")
}

func TestSubtasks_GenerateSubtasks_PersistsUnblocks(t *testing.T) {
	q := &generatorFakeQuerier{}
	plan := []tools.SubtaskInfo{
		{Title: "Crack the hash", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
		{Title: "Scan ports", Description: "map the surface", Type: "enumeration"},
	}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: generatorFakeProvider{plan: plan}},
	})

	require.NoError(t, stc.GenerateSubtasks(context.Background()))
	require.Len(t, q.subtasks, 2)
	assert.Equal(t, sql.NullString{String: "root via SSH", Valid: true}, q.subtasks[0].Unblocks)
	assert.False(t, q.subtasks[1].Unblocks.Valid, "a subtask without unblocks stores NULL")
}

func TestSubtasks_RefineSubtasks_PersistsUnblocksOnUpdateAndCreate(t *testing.T) {
	q := &generatorFakeQuerier{subtasks: []database.Subtask{
		{ID: 10, Status: database.SubtaskStatusCreated, Title: "next",
			Type:     database.StringToNullString("credential-access"),
			Unblocks: database.StringToNullString("root via SSH")},
	}}
	provider := generatorFakeProvider{refinedPatches: []tools.SubtaskInfoPatch{
		{ID: 10, SubtaskInfo: tools.SubtaskInfo{Title: "next updated", Description: "do it",
			Type: "credential-access", Unblocks: "root via SSH"}},
		{ID: 0, SubtaskInfo: tools.SubtaskInfo{Title: "crack admin hash", Description: "hashcat",
			Type: "credential-access", Unblocks: "admin panel access"}},
	}}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: provider},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))
	require.Len(t, q.subtasks, 2)
	byTitle := map[string]database.Subtask{}
	for _, st := range q.subtasks {
		byTitle[st.Title] = st
	}
	assert.Equal(t, sql.NullString{String: "root via SSH", Valid: true}, byTitle["next updated"].Unblocks,
		"the updated subtask keeps its persisted unblocks")
	assert.Equal(t, sql.NullString{String: "admin panel access", Valid: true}, byTitle["crack admin hash"].Unblocks,
		"a refined add stores its unblocks")
}

func TestSubtasks_RefineSubtasks_RemapsDependenciesToRecreatedIDs(t *testing.T) {
	q := &generatorFakeQuerier{subtasks: []database.Subtask{
		{ID: 9, Status: database.SubtaskStatusFinished, Title: "done"},
		{ID: 10, Status: database.SubtaskStatusCreated, Title: "next"},
	}}
	provider := generatorFakeProvider{refinedPatches: []tools.SubtaskInfoPatch{
		{ID: 10, SubtaskInfo: tools.SubtaskInfo{Title: "next updated", Description: "do it", DependsOn: []int64{9}}},
		{ID: 0, SubtaskInfo: tools.SubtaskInfo{Title: "after next", Description: "do it", DependsOn: []int64{10, 999}}},
	}}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: provider},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))
	require.Len(t, q.subtasks, 3)
	var kept, added database.Subtask
	for _, st := range q.subtasks {
		switch {
		case st.ID == 10:
			kept = st
		case st.Status == database.SubtaskStatusCreated && st.ID != 10:
			added = st
		}
	}
	assert.Equal(t, "next updated", kept.Title, "existing created subtask keeps its ID and is updated in place")
	assert.Equal(t, []int64{9}, kept.DependsOn, "finished dependency stays valid")
	assert.Equal(t, []int64{10}, added.DependsOn, "old id 10 remains valid; 999 is dropped")
}

func TestSubtasks_RefineSubtasks_MapsPredictedIDsToRealNewIDs(t *testing.T) {
	q := &generatorFakeQuerier{
		nextSubtaskID: 8000,
		subtasks: []database.Subtask{
			{ID: 7341, Status: database.SubtaskStatusFinished, Title: "enum"},
			{ID: 7342, Status: database.SubtaskStatusCreated, Title: "payload"},
		},
	}
	provider := generatorFakeProvider{refinedPatches: []tools.SubtaskInfoPatch{
		{ID: 7342, SubtaskInfo: tools.SubtaskInfo{Title: "payload", Description: "d"}},
		{ID: 7343, SubtaskInfo: tools.SubtaskInfo{Title: "foothold", Description: "d", DependsOn: []int64{7342}}},
		{ID: 7344, SubtaskInfo: tools.SubtaskInfo{Title: "root", Description: "d", DependsOn: []int64{7343}}},
		{ID: 7345, SubtaskInfo: tools.SubtaskInfo{Title: "verify", Description: "d", DependsOn: []int64{7344}}},
	}}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: provider},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))
	byTitle := map[string]database.Subtask{}
	for _, st := range q.subtasks {
		byTitle[st.Title] = st
	}
	assert.Equal(t, int64(7342), byTitle["payload"].ID, "existing subtask keeps its ID")
	assert.Equal(t, []int64{7342}, byTitle["foothold"].DependsOn)
	assert.Equal(t, []int64{byTitle["foothold"].ID}, byTitle["root"].DependsOn)
	assert.Equal(t, []int64{byTitle["root"].ID}, byTitle["verify"].DependsOn)
	assert.Equal(t, int64(8000), byTitle["foothold"].ID, "predicted id is mapped to the real created id")
}

func TestSubtasks_SelectReadySubtasks_RespectsDependenciesAndParallelGroups(t *testing.T) {
	parallel := sql.NullString{String: "recon", Valid: true}
	plan := []database.Subtask{
		{ID: 1, Status: database.SubtaskStatusCreated, ParallelGroup: parallel},
		{ID: 2, Status: database.SubtaskStatusCreated, ParallelGroup: parallel},
		{ID: 3, Status: database.SubtaskStatusCreated, ParallelGroup: parallel, DependsOn: []int64{1}},
		{ID: 4, Status: database.SubtaskStatusCreated},
	}

	chosen := selectReadySubtasks(plan, 4)
	require.Len(t, chosen, 2, "only the dependency-free subtasks of the group are ready")
	assert.Equal(t, int64(1), chosen[0].ID)
	assert.Equal(t, int64(2), chosen[1].ID)

	plan[0].Status = database.SubtaskStatusFinished
	chosen = selectReadySubtasks(plan, 4)
	require.Len(t, chosen, 2)
	assert.Equal(t, int64(2), chosen[0].ID)
	assert.Equal(t, int64(3), chosen[1].ID)

	noGroup := []database.Subtask{
		{ID: 10, Status: database.SubtaskStatusCreated},
		{ID: 11, Status: database.SubtaskStatusCreated},
	}
	chosen = selectReadySubtasks(noGroup, 4)
	require.Len(t, chosen, 1, "a subtask without a parallel group stays sequential")
	assert.Equal(t, int64(10), chosen[0].ID)

	failedDep := []database.Subtask{
		{ID: 20, Status: database.SubtaskStatusFailed},
		{ID: 21, Status: database.SubtaskStatusCreated, DependsOn: []int64{20}},
	}
	chosen = selectReadySubtasks(failedDep, 4)
	require.Len(t, chosen, 1, "a failed dependency does not deadlock the next subtask")
	assert.Equal(t, int64(21), chosen[0].ID)

	blocked := []database.Subtask{
		{ID: 30, Status: database.SubtaskStatusWaiting},
		{ID: 31, Status: database.SubtaskStatusCreated, DependsOn: []int64{30}},
	}
	chosen = selectReadySubtasks(blocked, 4)
	require.Len(t, chosen, 1, "an unresolved dependency falls back to the first planned subtask")
	assert.Equal(t, int64(30), chosen[0].ID)
}

func TestSubtasks_SelectReadySubtasks_FillsFreeSlotsFromOtherParallelGroups(t *testing.T) {
	g1 := sql.NullString{String: "g1", Valid: true}
	g2 := sql.NullString{String: "g2", Valid: true}
	plan := []database.Subtask{
		{ID: 1, Status: database.SubtaskStatusCreated, ParallelGroup: g1},
		{ID: 2, Status: database.SubtaskStatusCreated, ParallelGroup: g2},
		{ID: 3, Status: database.SubtaskStatusCreated, ParallelGroup: g2},
		{ID: 4, Status: database.SubtaskStatusCreated},
	}

	chosen := selectReadySubtasks(plan, 4)
	require.Len(t, chosen, 3, "free slots are filled with ready parallel subtasks from other groups")
	assert.Equal(t, int64(1), chosen[0].ID)
	assert.Equal(t, int64(2), chosen[1].ID)
	assert.Equal(t, int64(3), chosen[2].ID)
	for _, st := range chosen {
		assert.NotEqual(t, int64(4), st.ID, "a sequential subtask is never stolen into a parallel batch")
	}
}

func TestSubtasks_SelectReadySubtasks_PrefersParallelGroupOverEarlierSequential(t *testing.T) {
	g := sql.NullString{String: "recon-hosts", Valid: true}
	plan := []database.Subtask{
		{ID: 1, Status: database.SubtaskStatusCreated},
		{ID: 2, Status: database.SubtaskStatusCreated, ParallelGroup: g},
		{ID: 3, Status: database.SubtaskStatusCreated, ParallelGroup: g},
	}

	chosen := selectReadySubtasks(plan, 4)
	require.Len(t, chosen, 2, "the ready parallel group runs even when a sequential subtask comes first")
	assert.Equal(t, int64(2), chosen[0].ID)
	assert.Equal(t, int64(3), chosen[1].ID)

	plan[1].Status = database.SubtaskStatusFinished
	plan[2].Status = database.SubtaskStatusFinished
	chosen = selectReadySubtasks(plan, 4)
	require.Len(t, chosen, 1, "once the parallel group is done the sequential subtask runs alone")
	assert.Equal(t, int64(1), chosen[0].ID)
}

func TestSubtasks_AssignAutoParallelGroups(t *testing.T) {
	plan := []tools.SubtaskInfo{
		{Title: "recon a", Type: "recon"},
		{Title: "recon b", Type: "enumeration"},
		{Title: "setup", Type: "setup"},
		{Title: "dependent", Type: "exploitation", DependsOn: []int64{1}},
		{Title: "explicit", Type: "recon", ParallelGroup: "mine"},
	}
	assignAutoParallelGroups(plan)
	assert.Equal(t, autoParallelGroup, plan[0].ParallelGroup)
	assert.Equal(t, autoParallelGroup, plan[1].ParallelGroup)
	assert.Equal(t, []int64{3}, plan[0].DependsOn, "the group depends on the setup subtask at position 3")
	assert.Equal(t, []int64{3}, plan[1].DependsOn, "the group depends on the setup subtask at position 3")
	assert.Empty(t, plan[2].ParallelGroup, "setup must stay sequential")
	assert.Empty(t, plan[2].DependsOn, "setup stays without dependencies")
	assert.Empty(t, plan[3].ParallelGroup, "a dependent subtask is not independent")
	assert.Equal(t, []int64{1}, plan[3].DependsOn, "a dependent subtask keeps its own dependency")
	assert.Equal(t, "mine", plan[4].ParallelGroup, "an explicit group is preserved")
	assert.Empty(t, plan[4].DependsOn, "an explicit group is not given the setup prerequisite")

	// Without a setup subtask no dependency is added.
	noSetup := []tools.SubtaskInfo{
		{Title: "recon a", Type: "recon"},
		{Title: "recon b", Type: "enumeration"},
	}
	assignAutoParallelGroups(noSetup)
	assert.Equal(t, autoParallelGroup, noSetup[0].ParallelGroup)
	assert.Equal(t, autoParallelGroup, noSetup[1].ParallelGroup)
	assert.Empty(t, noSetup[0].DependsOn, "no setup means no added dependency")
	assert.Empty(t, noSetup[1].DependsOn, "no setup means no added dependency")

	// Setup at position 1 becomes the dependency once for each candidate.
	first := []tools.SubtaskInfo{
		{Title: "setup", Type: "setup"},
		{Title: "recon a", Type: "recon"},
		{Title: "recon b", Type: "enumeration"},
	}
	assignAutoParallelGroups(first)
	assert.Equal(t, []int64{1}, first[1].DependsOn, "setup position 1 is appended once")
	assert.Equal(t, []int64{1}, first[2].DependsOn, "setup position 1 is appended once")

	// A single independent subtask keeps its sequential default.
	single := []tools.SubtaskInfo{{Title: "only one", Type: "recon"}}
	assignAutoParallelGroups(single)
	assert.Empty(t, single[0].ParallelGroup)
}

func TestSubtasks_AssignAutoParallelGroupsPatches(t *testing.T) {
	plan := []tools.SubtaskInfoPatch{
		{ID: 1, SubtaskInfo: tools.SubtaskInfo{Title: "a", Type: "recon"}},
		{ID: 2, SubtaskInfo: tools.SubtaskInfo{Title: "b", Type: "web-testing"}},
		{ID: 3, SubtaskInfo: tools.SubtaskInfo{Title: "code", Type: "coding"}},
	}
	assignAutoParallelGroupsPatches(plan)
	assert.Equal(t, autoParallelGroup, plan[0].ParallelGroup)
	assert.Equal(t, autoParallelGroup, plan[1].ParallelGroup)
	assert.Empty(t, plan[0].DependsOn, "no setup means no added dependency")
	assert.Empty(t, plan[1].DependsOn, "no setup means no added dependency")
	assert.Empty(t, plan[2].ParallelGroup, "coding mutates the shared workspace and stays sequential")

	// A setup subtask with a real ID becomes a prerequisite of the group.
	withSetup := []tools.SubtaskInfoPatch{
		{ID: 7, SubtaskInfo: tools.SubtaskInfo{Title: "setup", Type: " setup "}},
		{ID: 8, SubtaskInfo: tools.SubtaskInfo{Title: "a", Type: "recon"}},
		{ID: 9, SubtaskInfo: tools.SubtaskInfo{Title: "b", Type: "web-testing"}},
	}
	assignAutoParallelGroupsPatches(withSetup)
	assert.Empty(t, withSetup[0].ParallelGroup, "setup must stay sequential")
	assert.Equal(t, autoParallelGroup, withSetup[1].ParallelGroup)
	assert.Equal(t, autoParallelGroup, withSetup[2].ParallelGroup)
	assert.Equal(t, []int64{7}, withSetup[1].DependsOn, "the group depends on the setup subtask ID")
	assert.Equal(t, []int64{7}, withSetup[2].DependsOn, "the group depends on the setup subtask ID")

	// A setup subtask with a zero ID adds no dependency (ID not yet known).
	zeroSetup := []tools.SubtaskInfoPatch{
		{SubtaskInfo: tools.SubtaskInfo{Title: "setup", Type: "setup"}},
		{ID: 8, SubtaskInfo: tools.SubtaskInfo{Title: "a", Type: "recon"}},
		{ID: 9, SubtaskInfo: tools.SubtaskInfo{Title: "b", Type: "web-testing"}},
	}
	assignAutoParallelGroupsPatches(zeroSetup)
	assert.Equal(t, autoParallelGroup, zeroSetup[1].ParallelGroup)
	assert.Equal(t, autoParallelGroup, zeroSetup[2].ParallelGroup)
	assert.Empty(t, zeroSetup[1].DependsOn, "a zero setup ID adds no dependency")
	assert.Empty(t, zeroSetup[2].DependsOn, "a zero setup ID adds no dependency")
}

func TestSubtasks_GenerateSubtasks_WritesNoMoreThanTheCeiling(t *testing.T) {
	q := &generatorFakeQuerier{}
	flowCtx := &FlowContext{
		DB: q, UserID: 3, FlowID: 7,
		Provider:  generatorFakeProvider{plan: numberedPlan(20)},
		Publisher: &cascadeFakePublisher{}, MsgLog: generatorFakeMsgLog{},
	}

	_, err := NewTaskWorker(context.Background(), flowCtx, "check the service", nil)

	require.NoError(t, err)
	titles := subtaskTitles(q.subtasks, database.SubtaskStatusCreated)
	require.Len(t, titles, 15)
	assert.Equal(t, "step 1", titles[0])
	assert.Equal(t, "step 15", titles[14], "the plan is cut from its tail")
}

func TestFlowContext_EndgameActive(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	budget := &config.Config{FlowTimeBudgetMinutes: 120, FlowEndgameWindowMinutes: 15}

	cases := []struct {
		name      string
		cfg       *config.Config
		startedAt time.Time
		want      bool
	}{
		{"no config disables endgame", nil, now.Add(-119 * time.Minute), false},
		{"zero budget disables endgame", &config.Config{}, now.Add(-119 * time.Minute), false},
		{"unknown start disables endgame", budget, time.Time{}, false},
		{"mid run is not endgame", budget, now.Add(-90 * time.Minute), false},
		{"inside the fifteen minute window", budget, now.Add(-106 * time.Minute), true},
		{"past the budget", budget, now.Add(-121 * time.Minute), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &FlowContext{Config: tc.cfg, StartedAt: tc.startedAt}
			assert.Equal(t, tc.want, fc.endgameActive(now))
		})
	}
}

func TestTask_EndgameLimitsParallelismToOne(t *testing.T) {
	cfg := &config.Config{
		ParallelSubtasksEnabled:  true,
		ParallelSubtasksMax:      4,
		FlowTimeBudgetMinutes:    120,
		FlowEndgameWindowMinutes: 15,
	}
	tw := &taskWorker{taskCtx: &TaskContext{FlowContext: FlowContext{
		Config:    cfg,
		StartedAt: time.Now().Add(-110 * time.Minute),
	}}}
	assert.Equal(t, 1, tw.parallelSubtasksLimit(), "endgame finishes one track at a time")

	tw.taskCtx.StartedAt = time.Now().Add(-60 * time.Minute)
	assert.Equal(t, 4, tw.parallelSubtasksLimit(), "outside the endgame window the configured parallelism applies")
}

func TestSubtasks_RefineSubtasks_SkipsTheRefinerDuringEndgame(t *testing.T) {
	plan := []database.Subtask{{ID: 2, Status: database.SubtaskStatusCreated, Title: "next step"}}
	q := &generatorFakeQuerier{subtasks: plan}
	cfg := &config.Config{FlowTimeBudgetMinutes: 120, FlowEndgameWindowMinutes: 15}
	stc := NewSubtaskController(&TaskContext{
		TaskID: 5,
		FlowContext: FlowContext{
			DB:        q,
			Config:    cfg,
			StartedAt: time.Now().Add(-110 * time.Minute),
			Provider:  generatorFakeProvider{refineErr: errors.New("refiner must not be called in endgame")},
		},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))
	assert.Equal(t, plan, q.subtasks, "the endgame must not create a new subtask")
}

func TestSubtasks_RefineSubtasks_LeavesTheRoomTheCeilingAllowsBesideWhatTheTaskHolds(t *testing.T) {
	var held []database.Subtask
	for i := range 12 {
		held = append(held, database.Subtask{ID: int64(i + 1), Status: database.SubtaskStatusFinished, Title: "done"})
	}
	q := &generatorFakeQuerier{subtasks: held}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: generatorFakeProvider{refined: numberedPlan(7)}},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))

	assert.Equal(t, []string{"step 1", "step 2", "step 3"}, subtaskTitles(q.subtasks, database.SubtaskStatusCreated))
	assert.Len(t, subtaskTitles(q.subtasks, database.SubtaskStatusFinished), 12)
}

func TestSubtasks_RefineSubtasks_SkipsTheModelWhenTheNextSubtaskIsAlreadyPlanned(t *testing.T) {
	plan := []database.Subtask{
		{ID: 1, Status: database.SubtaskStatusFinished, Title: "done"},
		{ID: 2, Status: database.SubtaskStatusCreated, Title: "next step"},
		{ID: 3, Status: database.SubtaskStatusCreated, Title: "later step"},
	}
	q := &generatorFakeQuerier{subtasks: plan}
	stc := NewSubtaskController(&TaskContext{
		TaskID:      5,
		FlowContext: FlowContext{DB: q, Provider: generatorFakeProvider{refineErr: errors.New("refiner must not be called")}},
	})

	require.NoError(t, stc.RefineSubtasks(context.Background()))
	assert.Equal(t, plan, q.subtasks, "the existing planned subtask is kept without a model call")
}

func TestSubtasks_GenerateSubtasks_RunsTheOriginalRequestForAnExplicitlyEmptyPlan(t *testing.T) {
	q := &generatorFakeQuerier{}
	pub := &cascadeFakePublisher{}
	flowCtx := &FlowContext{
		DB: q, UserID: 3, FlowID: 7,
		Provider:  generatorFakeProvider{plan: []tools.SubtaskInfo{}},
		Publisher: pub, MsgLog: generatorFakeMsgLog{},
	}
	const request = "Check the service and report what you find"

	worker, err := NewTaskWorker(context.Background(), flowCtx, request, nil)

	require.NoError(t, err)
	require.NotNil(t, worker)
	require.Len(t, q.subtasks, 1)
	assert.Equal(t, database.SubtaskStatusCreated, q.subtasks[0].Status)
	assert.Equal(t, "generated title", q.subtasks[0].Title)
	assert.Equal(t, request, q.subtasks[0].Description)
	assert.Empty(t, q.failedResults)
	require.Len(t, pub.taskSubtasks, 1)
	assert.Equal(t, q.subtasks, pub.taskSubtasks[0], "the executable fallback is published as the task plan")
}

func TestSubtasks_GenerateSubtasks_TakesAnAbsentPlanForAFailureRatherThanAnEmptyOne(t *testing.T) {
	q := &generatorFakeQuerier{}
	flowCtx := &FlowContext{
		DB: q, UserID: 3, FlowID: 7,
		Provider:  generatorFakeProvider{plan: nil},
		Publisher: &cascadeFakePublisher{}, MsgLog: generatorFakeMsgLog{},
	}

	_, err := NewTaskWorker(context.Background(), flowCtx, "check the service", nil)

	require.ErrorContains(t, err, "no subtasks generated")
	assert.Empty(t, q.subtasks, "a missing tool result must not turn into an executable request")
}

func TestSubtasks_RefineSubtasks_KeepsTheExistingPlanOnlyForModelFailures(t *testing.T) {
	modelFailure := fmt.Errorf("Moonshot refused the refinement: %w", providers.ErrAgentModelCall)
	storageFailure := errors.New("subtask read failed")
	for _, tc := range []struct {
		name        string
		plan        []database.Subtask
		providerErr error
		dbErr       error
		cancelled   bool
		wantErr     error
	}{
		{
			name: "model refusal keeps the next planned subtask",
			plan: []database.Subtask{{ID: 1, Status: database.SubtaskStatusFinished},
				{ID: 2, Status: database.SubtaskStatusCreated}},
			providerErr: modelFailure,
		},
		{
			name:        "model refusal without a remaining subtask still stops",
			plan:        []database.Subtask{{ID: 1, Status: database.SubtaskStatusFinished}},
			providerErr: modelFailure, wantErr: providers.ErrAgentModelCall,
		},
		{
			name:  "database failure still stops",
			dbErr: storageFailure, wantErr: storageFailure,
		},
		{
			name:        "cancelled model run still stops",
			plan:        []database.Subtask{{ID: 2, Status: database.SubtaskStatusCreated}},
			providerErr: modelFailure, cancelled: true, wantErr: providers.ErrAgentModelCall,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			q := &generatorFakeQuerier{subtasks: tc.plan, subtasksErr: tc.dbErr}
			stc := NewSubtaskController(&TaskContext{
				TaskID:      5,
				FlowContext: FlowContext{DB: q, Provider: generatorFakeProvider{refineErr: tc.providerErr}},
			})

			err := stc.RefineSubtasks(ctx)
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.wantErr)
			}
			assert.Equal(t, tc.plan, q.subtasks, "refiner failure must not mutate the original plan")
		})
	}
}
