package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/providers"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

type SubtaskController interface {
	LoadSubtasks(ctx context.Context, taskID int64, updater TaskUpdater) error
	GenerateSubtasks(ctx context.Context) error
	RefineSubtasks(ctx context.Context) error
	PopSubtask(ctx context.Context, updater TaskUpdater) (SubtaskWorker, error)
	PopSubtaskGroup(ctx context.Context, updater TaskUpdater, limit int) ([]SubtaskWorker, error)
	ListSubtasks(ctx context.Context) []SubtaskWorker
	GetSubtask(ctx context.Context, subtaskID int64) (SubtaskWorker, error)
	InvalidateSubtasks(subtaskIDs []int64)
}

type subtaskController struct {
	mx       *sync.Mutex
	taskCtx  *TaskContext
	subtasks map[int64]SubtaskWorker
}

func NewSubtaskController(taskCtx *TaskContext) SubtaskController {
	return &subtaskController{
		mx:       &sync.Mutex{},
		taskCtx:  taskCtx,
		subtasks: make(map[int64]SubtaskWorker),
	}
}

func (stc *subtaskController) LoadSubtasks(ctx context.Context, taskID int64, updater TaskUpdater) error {
	stc.mx.Lock()
	defer stc.mx.Unlock()

	subtasks, err := stc.taskCtx.DB.GetTaskSubtasks(ctx, taskID)
	if err != nil {
		return fmt.Errorf("failed to get subtasks for task %d: %w", taskID, err)
	}

	if len(subtasks) == 0 {
		return fmt.Errorf("no subtasks found for task %d: %w", taskID, ErrNothingToLoad)
	}

	for _, subtask := range subtasks {
		st, err := LoadSubtaskWorker(ctx, subtask, stc.taskCtx, updater)
		if err != nil {
			if errors.Is(err, ErrNothingToLoad) {
				continue
			}

			return fmt.Errorf("failed to create subtask worker: %w", err)
		}

		stc.subtasks[subtask.ID] = st
	}

	return nil
}

func (stc *subtaskController) GenerateSubtasks(ctx context.Context) error {
	plan, err := stc.taskCtx.Provider.GenerateSubtasks(ctx, stc.taskCtx.TaskID)
	if err != nil {
		return fmt.Errorf("failed to generate subtasks for task %d: %w", stc.taskCtx.TaskID, err)
	}

	if len(plan) == 0 {
		if plan == nil {
			return fmt.Errorf("no subtasks generated for task %d", stc.taskCtx.TaskID)
		}

		// An explicit empty generator plan means this task needs no decomposition.
		// Execute the original request as one subtask. A nil plan is not the same
		// thing: it also represents a missing result from a malformed tool call.
		plan = []tools.SubtaskInfo{{
			Title:       stc.taskCtx.TaskTitle,
			Description: stc.taskCtx.TaskInput,
		}}
	}

	// TODO: change it to insert subtasks in transaction
	plan = stc.withinCeiling(ctx, plan, 0)
	assignAutoParallelGroups(plan)
	createdIDs := make([]int64, len(plan))
	for i, info := range plan {
		created, err := stc.taskCtx.DB.CreateSubtask(ctx, database.CreateSubtaskParams{
			Status:        database.SubtaskStatusCreated,
			TaskID:        stc.taskCtx.TaskID,
			Title:         info.Title,
			Description:   info.Description,
			Type:          database.StringToNullString(info.Type),
			Evidence:      info.Evidence,
			BudgetSeconds: database.Int64ToNullInt32(int64(info.BudgetSeconds)),
			DependsOn:     info.DependsOn,
			ParallelGroup: database.StringToNullString(info.ParallelGroup),
			Unblocks:      database.StringToNullString(info.Unblocks),
		})
		if err != nil {
			return fmt.Errorf("failed to create subtask for task %d: %w", stc.taskCtx.TaskID, err)
		}
		createdIDs[i] = created.ID
	}

	// The generator expresses depends_on as 1-based positions in the plan; turn
	// those positions into real IDs once the rows exist.
	validIDs := make(map[int64]bool, len(createdIDs))
	for _, id := range createdIDs {
		validIDs[id] = true
	}
	for i, info := range plan {
		if len(info.DependsOn) == 0 {
			continue
		}
		deps := resolvePositionDependsOn(info.DependsOn, createdIDs, validIDs, createdIDs[i])
		if !slices.Equal(deps, info.DependsOn) {
			if err := stc.taskCtx.DB.UpdateSubtaskDependsOn(ctx, database.UpdateSubtaskDependsOnParams{
				ID: createdIDs[i], DependsOn: deps,
			}); err != nil {
				return fmt.Errorf("failed to update subtask dependencies for task %d: %w", stc.taskCtx.TaskID, err)
			}
		}
	}

	return nil
}

func (stc *subtaskController) withinCeiling(ctx context.Context, plan []tools.SubtaskInfo, held int) []tools.SubtaskInfo {
	room := max(providers.TasksNumberLimit-held, 0)
	if len(plan) <= room {
		return plan
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"flow_id": stc.taskCtx.FlowID,
		"task_id": stc.taskCtx.TaskID,
		"planned": len(plan),
		"held":    held,
		"ceiling": providers.TasksNumberLimit,
	}).Warn("the plan is longer than the subtask ceiling allows, dropping its tail")

	return plan[:room]
}

func (stc *subtaskController) RefineSubtasks(ctx context.Context) error {
	// Endgame: inside the last minutes before the external wall-clock budget,
	// do not create any new subtask. A plan extension launched now would never
	// run (campaign 58, subtasks 7491-7493); finish the current track instead.
	if stc.taskCtx.endgameActive(time.Now()) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{
			"flow_id":    stc.taskCtx.FlowID,
			"task_id":    stc.taskCtx.TaskID,
			"budget_min": stc.taskCtx.Config.FlowTimeBudgetMinutes,
			"window_min": stc.taskCtx.Config.FlowEndgameWindowMinutes,
			"started_at": stc.taskCtx.StartedAt,
		}).Warn("endgame window active: skipping subtask refinement, no new subtask will be created")
		return nil
	}

	subtasks, err := stc.taskCtx.DB.GetTaskSubtasks(ctx, stc.taskCtx.TaskID)
	if err != nil {
		return fmt.Errorf("failed to get task %d subtasks: %w", stc.taskCtx.TaskID, err)
	}

	// Deterministic fast path: while at least two planned subtasks remain, the
	// next work is already defined and a refiner call only restates it. The LLM
	// refiner runs when the plan is down to its last planned subtask (short-plan
	// extension) or exhausted, or when the context is already stopped.
	if ctx.Err() == nil {
		created := 0
		for _, subtask := range subtasks {
			if subtask.Status == database.SubtaskStatusCreated {
				created++
			}
		}
		if created >= 2 {
			logrus.WithContext(ctx).WithFields(logrus.Fields{
				"task_id": stc.taskCtx.TaskID,
				"planned": created,
			}).Debug("subtask refiner skipped: the next planned subtasks already exist")

			return nil
		}
	}

	plan, err := stc.taskCtx.Provider.RefineSubtasks(ctx, stc.taskCtx.TaskID)
	if err != nil {
		// Refinement is advisory while a previously planned subtask remains.
		// A model refusal must not strand the task, but a database failure,
		// cancellation, or a missing remaining plan still needs its normal error.
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) && errors.Is(err, providers.ErrAgentModelCall) {
			for _, subtask := range subtasks {
				if subtask.Status == database.SubtaskStatusCreated {
					logrus.WithContext(ctx).WithError(err).WithField("task_id", stc.taskCtx.TaskID).
						Warn("subtask refiner failed; continuing the existing plan")
					return nil
				}
			}
		}
		return fmt.Errorf("failed to refine subtasks for task %d: %w", stc.taskCtx.TaskID, err)
	}

	if len(plan) == 0 {
		return nil // no subtasks refined
	}

	subtaskIDs := make([]int64, 0, len(subtasks))
	createdSet := make(map[int64]bool)
	for _, subtask := range subtasks {
		if subtask.Status == database.SubtaskStatusCreated {
			subtaskIDs = append(subtaskIDs, subtask.ID)
			createdSet[subtask.ID] = true
		}
	}

	plan = stc.withinCeilingPatches(ctx, plan, len(subtasks)-len(subtaskIDs))
	assignAutoParallelGroupsPatches(plan)

	kept := make(map[int64]bool, len(plan))
	for _, info := range plan {
		if info.ID != 0 && createdSet[info.ID] {
			kept[info.ID] = true
		}
	}
	removed := make([]int64, 0)
	for _, id := range subtaskIDs {
		if !kept[id] {
			removed = append(removed, id)
		}
	}
	if len(removed) > 0 {
		if err := stc.taskCtx.DB.DeleteSubtasks(ctx, removed); err != nil {
			return fmt.Errorf("failed to delete subtasks for task %d: %w", stc.taskCtx.TaskID, err)
		}
		stc.InvalidateSubtasks(removed)
	}

	validIDs := make(map[int64]bool, len(subtasks)+len(plan))
	for _, subtask := range subtasks {
		validIDs[subtask.ID] = true
	}
	for _, id := range removed {
		delete(validIDs, id)
	}

	// Keep existing created subtasks in place (their IDs stay stable); create only
	// genuinely new entries. The refiner may predict the next sequential IDs for
	// entries it adds in the same patch, so map those predicted IDs to the rows
	// actually created before remapping depends_on.
	// TODO: change it to insert subtasks in transaction and union it with delete ones
	newIDs := make([]int64, len(plan))
	planToNewID := make(map[int64]int64, len(plan))
	for i, info := range plan {
		if info.ID != 0 && createdSet[info.ID] {
			if _, err := stc.taskCtx.DB.UpdateSubtaskPlanning(ctx, database.UpdateSubtaskPlanningParams{
				ID:            info.ID,
				Title:         info.Title,
				Description:   info.Description,
				Type:          database.StringToNullString(info.Type),
				Evidence:      info.Evidence,
				BudgetSeconds: database.Int64ToNullInt32(int64(info.BudgetSeconds)),
				DependsOn:     info.DependsOn,
				ParallelGroup: database.StringToNullString(info.ParallelGroup),
				Unblocks:      database.StringToNullString(info.Unblocks),
			}); err != nil {
				return fmt.Errorf("failed to update subtask %d for task %d: %w", info.ID, stc.taskCtx.TaskID, err)
			}
			newIDs[i] = info.ID
			planToNewID[info.ID] = info.ID
			continue
		}
		created, err := stc.taskCtx.DB.CreateSubtask(ctx, database.CreateSubtaskParams{
			Status:        database.SubtaskStatusCreated,
			TaskID:        stc.taskCtx.TaskID,
			Title:         info.Title,
			Description:   info.Description,
			Type:          database.StringToNullString(info.Type),
			Evidence:      info.Evidence,
			BudgetSeconds: database.Int64ToNullInt32(int64(info.BudgetSeconds)),
			DependsOn:     info.DependsOn,
			ParallelGroup: database.StringToNullString(info.ParallelGroup),
			Unblocks:      database.StringToNullString(info.Unblocks),
		})
		if err != nil {
			return fmt.Errorf("failed to create subtask for task %d: %w", stc.taskCtx.TaskID, err)
		}
		newIDs[i] = created.ID
		if info.ID != 0 {
			planToNewID[info.ID] = created.ID
		}
		validIDs[created.ID] = true
	}

	for i, info := range plan {
		if len(info.DependsOn) == 0 {
			continue
		}
		deps := remapDependsOn(ctx, info.DependsOn, planToNewID, validIDs, newIDs[i])
		if !slices.Equal(deps, info.DependsOn) {
			if err := stc.taskCtx.DB.UpdateSubtaskDependsOn(ctx, database.UpdateSubtaskDependsOnParams{
				ID: newIDs[i], DependsOn: deps,
			}); err != nil {
				return fmt.Errorf("failed to update subtask dependencies for task %d: %w", stc.taskCtx.TaskID, err)
			}
		}
	}

	return nil
}

func (stc *subtaskController) withinCeilingPatches(
	ctx context.Context,
	plan []tools.SubtaskInfoPatch,
	held int,
) []tools.SubtaskInfoPatch {
	room := max(providers.TasksNumberLimit-held, 0)
	if len(plan) <= room {
		return plan
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"flow_id": stc.taskCtx.FlowID,
		"task_id": stc.taskCtx.TaskID,
		"planned": len(plan),
		"held":    held,
		"ceiling": providers.TasksNumberLimit,
	}).Warn("the refined plan is longer than the subtask ceiling allows, dropping its tail")

	return plan[:room]
}

// resolvePositionDependsOn turns the generator's 1-based positions into real
// subtask IDs and drops unknown, duplicate or self dependencies.
func resolvePositionDependsOn(deps []int64, ids []int64, validIDs map[int64]bool, selfID int64) []int64 {
	out := make([]int64, 0, len(deps))
	seen := make(map[int64]bool, len(deps))
	for _, dep := range deps {
		mapped := dep
		if dep >= 1 && dep <= int64(len(ids)) {
			mapped = ids[dep-1]
		}
		if mapped == selfID || !validIDs[mapped] || seen[mapped] {
			continue
		}
		seen[mapped] = true
		out = append(out, mapped)
	}
	if len(out) == 0 {
		return nil
	}

	return out
}

// remapDependsOn follows recreated subtask IDs and drops references that do not
// exist after the refinement (old removed IDs, phantoms, self dependency).
func remapDependsOn(
	ctx context.Context,
	deps []int64,
	oldToNew map[int64]int64,
	validIDs map[int64]bool,
	selfID int64,
) []int64 {
	out := make([]int64, 0, len(deps))
	seen := make(map[int64]bool, len(deps))
	for _, dep := range deps {
		mapped := dep
		if newID, ok := oldToNew[dep]; ok {
			mapped = newID
		}
		if mapped == selfID || !validIDs[mapped] || seen[mapped] {
			logrus.WithContext(ctx).WithFields(logrus.Fields{
				"dependency": dep,
				"mapped":     mapped,
				"self_id":    selfID,
			}).Warn("dropping unresolved subtask dependency")
			continue
		}
		seen[mapped] = true
		out = append(out, mapped)
	}
	if len(out) == 0 {
		return nil
	}

	return out
}

// autoParallelGroup is the label assigned to independent subtasks planned
// without an explicit parallel_group. Without it, selectReadySubtasks runs them
// one at a time even though nothing orders them, starving the worker slots.
const autoParallelGroup = "auto-parallel"

// isAutoParallelEligible reports whether a subtask type may share the auto
// parallel group. Setup and coding mutate the shared workspace and reporting
// narrates the whole task, so they stay sequential.
func isAutoParallelEligible(subtaskType string) bool {
	switch strings.ToLower(strings.TrimSpace(subtaskType)) {
	case "setup", "coding", "reporting":
		return false
	default:
		return true
	}
}

// isSetupSubtaskType reports whether a subtask is the setup prerequisite of the
// plan. A setup subtask is sequential, so the auto parallel group must depend on
// it to avoid running before the workspace is prepared.
func isSetupSubtaskType(subtaskType string) bool {
	return strings.ToLower(strings.TrimSpace(subtaskType)) == "setup"
}

// assignAutoParallelGroups groups the independent subtasks of a generated plan
// that carry neither a dependency nor an explicit parallel group. A plan with
// fewer than two such subtasks is left untouched. When the plan contains a setup
// subtask, every grouped subtask also depends on it so the auto parallel group
// cannot starve it.
func assignAutoParallelGroups(plan []tools.SubtaskInfo) {
	setupPos := 0
	for i := range plan {
		if isSetupSubtaskType(plan[i].Type) {
			setupPos = i + 1
			break
		}
	}

	candidates := make([]int, 0, len(plan))
	for i := range plan {
		if len(plan[i].DependsOn) > 0 || plan[i].ParallelGroup != "" {
			continue
		}
		if !isAutoParallelEligible(plan[i].Type) {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) < 2 {
		return
	}
	for _, i := range candidates {
		plan[i].ParallelGroup = autoParallelGroup
		if setupPos > 0 && !slices.Contains(plan[i].DependsOn, int64(setupPos)) {
			plan[i].DependsOn = append(plan[i].DependsOn, int64(setupPos))
		}
	}
}

// assignAutoParallelGroupsPatches is the refinement counterpart: it groups the
// independent planned subtasks of the refined plan (existing or freshly added)
// that still have no dependency and no parallel group. Patch dependencies are
// real or predicted IDs, so the setup prerequisite is captured by its ID, not by
// its plan position.
func assignAutoParallelGroupsPatches(plan []tools.SubtaskInfoPatch) {
	var setupID int64
	for i := range plan {
		if isSetupSubtaskType(plan[i].Type) {
			setupID = plan[i].ID
			break
		}
	}

	candidates := make([]int, 0, len(plan))
	for i := range plan {
		if len(plan[i].DependsOn) > 0 || plan[i].ParallelGroup != "" {
			continue
		}
		if !isAutoParallelEligible(plan[i].Type) {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) < 2 {
		return
	}
	for _, i := range candidates {
		plan[i].ParallelGroup = autoParallelGroup
		if setupID != 0 && !slices.Contains(plan[i].DependsOn, setupID) {
			plan[i].DependsOn = append(plan[i].DependsOn, setupID)
		}
	}
}

func isPlannedSubtask(status database.SubtaskStatus) bool {
	return status == database.SubtaskStatusCreated || status == database.SubtaskStatusWaiting
}

// selectReadySubtasks picks the next runnable batch. A subtask whose depends_on
// are all finished or failed is ready. A ready subtask without a parallel_group
// runs alone (sequential default); ready subtasks sharing the same non-empty
// parallel_group may run together, bounded by limit. Ready parallel groups are
// preferred over a sequential subtask even when the sequential one appears
// earlier in the plan, so a parallel group is never starved behind a serial
// task. When no subtask is ready because of an unresolved dependency, the first
// planned subtask is returned as a fail-safe so the task cannot deadlock.
func selectReadySubtasks(subtasks []database.Subtask, limit int) []database.Subtask {
	if limit < 1 {
		limit = 1
	}

	statuses := make(map[int64]database.SubtaskStatus, len(subtasks))
	for _, st := range subtasks {
		statuses[st.ID] = st.Status
	}
	depsReady := func(st database.Subtask) bool {
		for _, depID := range st.DependsOn {
			status, ok := statuses[depID]
			if !ok || (status != database.SubtaskStatusFinished && status != database.SubtaskStatusFailed) {
				return false
			}
		}

		return true
	}

	var fallback, firstReady, firstSequential *database.Subtask
	for i := range subtasks {
		if !isPlannedSubtask(subtasks[i].Status) {
			continue
		}
		if fallback == nil {
			fallback = &subtasks[i]
		}
		if !depsReady(subtasks[i]) {
			continue
		}
		if subtasks[i].ParallelGroup.Valid && subtasks[i].ParallelGroup.String != "" {
			firstReady = &subtasks[i]
			break
		}
		if firstSequential == nil {
			firstSequential = &subtasks[i]
		}
	}
	if firstReady == nil {
		if firstSequential != nil {
			return []database.Subtask{*firstSequential}
		}
		if fallback == nil {
			return nil
		}

		return []database.Subtask{*fallback}
	}

	group := firstReady.ParallelGroup.String
	chosen := make([]database.Subtask, 0, limit)
	picked := make(map[int64]bool, limit)
	for _, st := range subtasks {
		if !isPlannedSubtask(st.Status) || !depsReady(st) {
			continue
		}
		if !st.ParallelGroup.Valid || st.ParallelGroup.String != group {
			continue
		}
		chosen = append(chosen, st)
		picked[st.ID] = true
		if len(chosen) >= limit {
			break
		}
	}

	// Work-stealing: fill the free slots with any other ready subtask that
	// explicitly declared a non-empty parallel_group. A sequential subtask
	// (no parallel_group) is never stolen into a parallel batch.
	if len(chosen) < limit {
		for _, st := range subtasks {
			if len(chosen) >= limit {
				break
			}
			if picked[st.ID] || !isPlannedSubtask(st.Status) || !depsReady(st) {
				continue
			}
			if !st.ParallelGroup.Valid || st.ParallelGroup.String == "" {
				continue
			}
			chosen = append(chosen, st)
			picked[st.ID] = true
		}
	}

	return chosen
}

func (stc *subtaskController) PopSubtaskGroup(ctx context.Context, updater TaskUpdater, limit int) ([]SubtaskWorker, error) {
	stc.mx.Lock()
	defer stc.mx.Unlock()

	subtasks, err := stc.taskCtx.DB.GetTaskSubtasks(ctx, stc.taskCtx.TaskID)
	if err != nil {
		return nil, fmt.Errorf("failed to get task subtasks for task %d: %w", stc.taskCtx.TaskID, err)
	}

	chosen := selectReadySubtasks(subtasks, limit)
	if len(chosen) == 0 {
		return nil, nil
	}

	workers := make([]SubtaskWorker, 0, len(chosen))
	for _, stdb := range chosen {
		st, ok := stc.subtasks[stdb.ID]
		if !ok {
			st, err = NewSubtaskWorker(ctx, stc.taskCtx, stdb.ID, stdb.Title, stdb.Description, updater)
			if err != nil {
				return nil, fmt.Errorf("failed to create subtask worker: %w", err)
			}
			stc.subtasks[stdb.ID] = st
		}
		workers = append(workers, st)
	}

	return workers, nil
}

func (stc *subtaskController) PopSubtask(ctx context.Context, updater TaskUpdater) (SubtaskWorker, error) {
	stc.mx.Lock()
	defer stc.mx.Unlock()

	subtasks, err := stc.taskCtx.DB.GetTaskPlannedSubtasks(ctx, stc.taskCtx.TaskID)
	if err != nil {
		return nil, fmt.Errorf("failed to get task planned subtasks: %w", err)
	}

	if len(subtasks) == 0 {
		return nil, nil
	}

	stdb := subtasks[0]
	if st, ok := stc.subtasks[stdb.ID]; ok {
		return st, nil
	}

	st, err := NewSubtaskWorker(ctx, stc.taskCtx, stdb.ID, stdb.Title, stdb.Description, updater)
	if err != nil {
		return nil, fmt.Errorf("failed to create subtask worker: %w", err)
	}

	stc.subtasks[stdb.ID] = st

	return st, nil
}

func (stc *subtaskController) ListSubtasks(ctx context.Context) []SubtaskWorker {
	stc.mx.Lock()
	defer stc.mx.Unlock()

	subtasks := make([]SubtaskWorker, 0)
	for _, subtask := range stc.subtasks {
		subtasks = append(subtasks, subtask)
	}

	sort.Slice(subtasks, func(i, j int) bool {
		return subtasks[i].GetSubtaskID() < subtasks[j].GetSubtaskID()
	})

	return subtasks
}

func (stc *subtaskController) GetSubtask(ctx context.Context, subtaskID int64) (SubtaskWorker, error) {
	stc.mx.Lock()
	defer stc.mx.Unlock()

	subtask, ok := stc.subtasks[subtaskID]
	if !ok {
		return nil, fmt.Errorf("subtask not found")
	}

	return subtask, nil
}

// InvalidateSubtasks drops workers deleted outside this controller,
// preventing stale cache lookups.
func (stc *subtaskController) InvalidateSubtasks(subtaskIDs []int64) {
	if len(subtaskIDs) == 0 {
		return
	}

	stc.mx.Lock()
	defer stc.mx.Unlock()

	for _, id := range subtaskIDs {
		delete(stc.subtasks, id)
	}
}
