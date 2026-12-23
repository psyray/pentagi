package providers

import (
	"fmt"
	"slices"
	"strings"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

// isSetupLikeType reports whether a subtask type belongs to the setup family that
// must not be re-planned once a setup has already run in the task.
func isSetupLikeType(subtaskType string) bool {
	switch strings.ToLower(strings.TrimSpace(subtaskType)) {
	case "setup", "coding", "verification":
		return true
	default:
		return false
	}
}

// maxSetupLikeRuns is the number of finished or failed setup-like subtasks
// after which the refiner must stop re-planning setup work. A first failed or
// finished setup may legitimately be followed by one more attempt (for example
// after an environment reset); a third attempt is the setup debt loop.
const maxSetupLikeRuns = 2

// setupRunsExhausted reports whether the task already used its setup attempts.
func setupRunsExhausted(subtasks []database.Subtask) bool {
	runs := 0
	for _, st := range subtasks {
		if (st.Status == database.SubtaskStatusFinished || st.Status == database.SubtaskStatusFailed) &&
			isSetupLikeType(st.Type.String) {
			runs++
		}
	}

	return runs >= maxSetupLikeRuns
}

// applySubtaskOperations applies delta operations to the current planned subtasks
// and returns the updated list of SubtaskInfoPatch. Operations are applied in order.
// Returns an error if any operation has missing required fields.
func applySubtaskOperations(
	planned []database.Subtask,
	patch tools.SubtaskPatch,
	blockSetupReplan bool,
	nextNewID int64,
	logger *logrus.Entry,
) ([]tools.SubtaskInfoPatch, error) {
	logger.WithFields(logrus.Fields{
		"planned_count":    len(planned),
		"operations_count": len(patch.Operations),
		"message":          patch.Message,
	}).Debug("applying subtask operations")

	patch = fixSubtaskPatch(planned, patch, nextNewID)

	// Convert database.Subtask to tools.SubtaskInfo with IDs
	result := make([]tools.SubtaskInfoPatch, 0, len(planned))
	for _, st := range planned {
		result = append(result, tools.SubtaskInfoPatch{
			ID:          st.ID,
			SubtaskInfo: subtaskInfoFromDB(st),
		})
	}

	// Build ID -> index map for position lookups
	idToIdx := buildIndexMap(result)

	// Track removals separately to avoid modifying the slice during iteration
	removed := make(map[int64]bool)

	// First pass: process removals and modifications in-place
	for i, op := range patch.Operations {
		opLogger := logger.WithFields(logrus.Fields{
			"operation_index": i,
			"operation":       op.Op,
			"id":              op.ID,
			"after_id":        op.AfterID,
		})

		switch op.Op {
		case tools.SubtaskOpRemove:
			if op.ID == nil {
				err := fmt.Errorf("operation %d: remove operation missing required id field", i)
				opLogger.Error(err.Error())
				return nil, err
			}
			if _, ok := idToIdx[*op.ID]; !ok {
				err := fmt.Errorf("operation %d: subtask with id %d not found for removal", i, *op.ID)
				opLogger.Error(err.Error())
				return nil, err
			}
			removed[*op.ID] = true
			opLogger.WithField("subtask_id", *op.ID).Debug("marked subtask for removal")

		case tools.SubtaskOpModify:
			if op.ID == nil {
				err := fmt.Errorf("operation %d: modify operation missing required id field", i)
				opLogger.Error(err.Error())
				return nil, err
			}
			if op.Title == "" && op.Description == "" && op.Type == "" && len(op.Evidence) == 0 && op.BudgetSeconds == 0 && op.DependsOn == nil && op.ParallelGroup == "" && op.Unblocks == "" {
				err := fmt.Errorf("operation %d: modify operation requires at least one field to change (title, description, type, evidence, budget_seconds, depends_on, parallel_group or unblocks)", i)
				opLogger.Error(err.Error())
				return nil, err
			}
			idx, ok := idToIdx[*op.ID]
			if !ok {
				err := fmt.Errorf("operation %d: subtask with id %d not found for modification", i, *op.ID)
				opLogger.Error(err.Error())
				return nil, err
			}
			// Only update fields that are provided
			if op.Title != "" {
				result[idx].Title = op.Title
				opLogger.WithField("new_title", op.Title).Debug("updated subtask title")
			}
			if op.Description != "" {
				result[idx].Description = op.Description
				opLogger.WithField("new_description_len", len(op.Description)).Debug("updated subtask description")
			}
			// "none" clears the value; an empty field leaves the existing one untouched.
			if op.Type != "" {
				switch {
				case op.Type == tools.SubtaskMetadataNone:
					result[idx].Type = ""
				case blockSetupReplan && isSetupLikeType(op.Type) && !isSetupLikeType(result[idx].Type):
					opLogger.WithField("type", op.Type).Warn("a setup-like subtask already ran in this task, refusing to retype a subtask as setup-like")
				default:
					result[idx].Type = op.Type
				}
			}
			if len(op.Evidence) > 0 {
				result[idx].Evidence = op.Evidence
			}
			if op.BudgetSeconds > 0 {
				result[idx].BudgetSeconds = op.BudgetSeconds
			}
			if op.DependsOn != nil {
				result[idx].DependsOn = op.DependsOn
			}
			if op.ParallelGroup != "" {
				if op.ParallelGroup == tools.SubtaskMetadataNone {
					result[idx].ParallelGroup = ""
				} else {
					result[idx].ParallelGroup = op.ParallelGroup
				}
			}
			// "none" clears the value; an empty field leaves the existing one untouched.
			if op.Unblocks != "" {
				if op.Unblocks == tools.SubtaskMetadataNone {
					result[idx].Unblocks = ""
				} else {
					result[idx].Unblocks = op.Unblocks
				}
			}
		}
	}

	// Build result list (excluding removed subtasks)
	if len(removed) > 0 {
		filtered := make([]tools.SubtaskInfoPatch, 0, len(result)-len(removed))
		for _, st := range result {
			if !removed[st.ID] {
				filtered = append(filtered, st)
			}
		}
		result = filtered
		logger.WithField("removed_count", len(removed)).Debug("filtered out removed subtasks")
	}

	// Rebuild index map for the filtered result
	idToIdx = buildIndexMap(result)

	// Second pass: process adds and reorders with position awareness
	added := 0
	for i, op := range patch.Operations {
		opLogger := logger.WithFields(logrus.Fields{
			"operation_index": i,
			"operation":       op.Op,
			"id":              op.ID,
			"after_id":        op.AfterID,
		})

		switch op.Op {
		case tools.SubtaskOpAdd:
			if op.Title == "" {
				err := fmt.Errorf("operation %d: add operation missing required title field", i)
				opLogger.Error(err.Error())
				return nil, err
			}
			if op.Description == "" {
				err := fmt.Errorf("operation %d: add operation missing required description field", i)
				opLogger.Error(err.Error())
				return nil, err
			}
			if blockSetupReplan && isSetupLikeType(op.Type) {
				opLogger.WithField("type", op.Type).Warn("a setup-like subtask already ran in this task, refusing to add another one")
				continue
			}

			newID := int64(0)
			if nextNewID > 0 {
				newID = nextNewID + int64(added)
				added++
			}
			newSubtask := tools.SubtaskInfoPatch{
				ID: newID, // zero without a predicted id; the controller maps it to the real one
				SubtaskInfo: tools.SubtaskInfo{
					Title:         op.Title,
					Description:   op.Description,
					Type:          tools.NormalizeSubtaskMetadata(op.Type),
					Evidence:      op.Evidence,
					BudgetSeconds: op.BudgetSeconds,
					DependsOn:     op.DependsOn,
					ParallelGroup: tools.NormalizeSubtaskMetadata(op.ParallelGroup),
					Unblocks:      tools.NormalizeSubtaskMetadata(op.Unblocks),
				},
			}

			insertIdx := calculateInsertIndex(op.AfterID, idToIdx, len(result))
			result = slices.Insert(result, insertIdx, newSubtask)

			// Rebuild index map after insertion
			idToIdx = buildIndexMap(result)

			opLogger.WithFields(logrus.Fields{
				"insert_idx": insertIdx,
				"title":      op.Title,
			}).Debug("inserted new subtask")

		case tools.SubtaskOpReorder:
			if op.ID == nil {
				err := fmt.Errorf("operation %d: reorder operation missing required id field", i)
				opLogger.Error(err.Error())
				return nil, err
			}

			currentIdx, ok := idToIdx[*op.ID]
			if !ok {
				err := fmt.Errorf("operation %d: subtask with id %d not found for reorder", i, *op.ID)
				opLogger.Error(err.Error())
				return nil, err
			}

			// Remove from current position
			subtaskToMove := result[currentIdx]
			result = slices.Delete(result, currentIdx, currentIdx+1)

			// Rebuild index map after deletion
			idToIdx = buildIndexMap(result)

			// Calculate new position and insert
			insertIdx := calculateInsertIndex(op.AfterID, idToIdx, len(result))
			result = slices.Insert(result, insertIdx, subtaskToMove)

			// Rebuild index map after insertion
			idToIdx = buildIndexMap(result)

			opLogger.WithFields(logrus.Fields{
				"from_idx": currentIdx,
				"to_idx":   insertIdx,
			}).Debug("reordered subtask")
		}
	}

	logger.WithFields(logrus.Fields{
		"final_count":   len(result),
		"initial_count": len(planned),
	}).Debug("completed applying subtask operations")

	return result, nil
}

// convertSubtaskInfoPatch removes the ID field from the subtasks info patches
func convertSubtaskInfoPatch(subtasks []tools.SubtaskInfoPatch) []tools.SubtaskInfo {
	result := make([]tools.SubtaskInfo, 0, len(subtasks))
	for _, st := range subtasks {
		result = append(result, st.SubtaskInfo)
	}
	return result
}

// subtaskInfoFromDB carries a planned subtask's persisted planning metadata
// into the tools layer. A NULL type or budget becomes the zero value, and a
// NULL evidence array becomes a nil slice, matching the optional contract.
func subtaskInfoFromDB(st database.Subtask) tools.SubtaskInfo {
	return tools.SubtaskInfo{
		Title:         st.Title,
		Description:   st.Description,
		Type:          tools.NormalizeSubtaskMetadata(st.Type.String),
		Evidence:      st.Evidence,
		BudgetSeconds: tools.Int64(int64(st.BudgetSeconds.Int32)),
		DependsOn:     st.DependsOn,
		ParallelGroup: tools.NormalizeSubtaskMetadata(st.ParallelGroup.String),
		Unblocks:      tools.NormalizeSubtaskMetadata(st.Unblocks.String),
	}
}

// buildIndexMap creates a map from subtask ID to its index in the slice.
// Note: Subtasks with ID=0 (newly added) are excluded from the map
// to avoid collisions, as they don't have database IDs yet.
func buildIndexMap(subtasks []tools.SubtaskInfoPatch) map[int64]int {
	idToIdx := make(map[int64]int, len(subtasks))
	for i, st := range subtasks {
		if st.ID != 0 {
			idToIdx[st.ID] = i
		}
	}
	return idToIdx
}

// calculateInsertIndex determines the insertion index based on afterID
func calculateInsertIndex(afterID *int64, idToIdx map[int64]int, length int) int {
	if afterID == nil || *afterID == 0 {
		return 0 // Insert at beginning
	}

	if idx, ok := idToIdx[*afterID]; ok {
		return idx + 1 // Insert after the referenced subtask
	}

	// AfterID not found, append to end
	return length
}

// maxSubtaskID returns the largest persisted subtask ID, or 0 when none exist.
func maxSubtaskID(subtasks []database.Subtask) int64 {
	var maxID int64
	for _, st := range subtasks {
		if st.ID > maxID {
			maxID = st.ID
		}
	}

	return maxID
}

// fixSubtaskPatch normalizes and filters a patch before applying it.
func fixSubtaskPatch(planned []database.Subtask, patch tools.SubtaskPatch, nextNewID int64) tools.SubtaskPatch {
	newPatch := tools.SubtaskPatch{
		Operations: make([]tools.SubtaskOperation, 0, len(patch.Operations)),
		Message:    patch.Message,
	}

	plannedMap := make(map[int64]tools.SubtaskInfoPatch)
	for _, st := range planned {
		plannedMap[st.ID] = tools.SubtaskInfoPatch{
			ID:          st.ID,
			SubtaskInfo: subtaskInfoFromDB(st),
		}
	}
	isEmptyID := func(id *int64) bool {
		return id == nil || *id == 0
	}
	isPlannedID := func(id *int64) bool {
		if isEmptyID(id) {
			return false
		}
		if _, ok := plannedMap[*id]; !ok {
			return false
		}
		return true
	}
	cleanID := func(id *int64) *int64 {
		if isEmptyID(id) || !isPlannedID(id) {
			return nil
		}
		return id
	}
	isPredictedID := func(id *int64) bool {
		if isEmptyID(id) || nextNewID <= 0 {
			return false
		}
		return *id >= nextNewID && *id < nextNewID+int64(len(patch.Operations)+1)
	}
	cleanAfterID := func(id *int64) *int64 {
		if isEmptyID(id) {
			return nil
		}
		if isPlannedID(id) || isPredictedID(id) {
			return id
		}
		return nil
	}

	for _, op := range patch.Operations {
		switch op.Op {
		case tools.SubtaskOpAdd:
			if op.Title == "" || op.Description == "" {
				continue
			}
			newPatch.Operations = append(newPatch.Operations, tools.SubtaskOperation{
				Op:            op.Op,
				ID:            nil, // Generate new ID
				AfterID:       cleanAfterID(op.AfterID),
				Title:         op.Title,
				Description:   op.Description,
				Type:          op.Type,
				Evidence:      op.Evidence,
				BudgetSeconds: op.BudgetSeconds,
				DependsOn:     op.DependsOn,
				ParallelGroup: op.ParallelGroup,
				Unblocks:      op.Unblocks,
			})
		case tools.SubtaskOpRemove:
			if isEmptyID(op.ID) || !isPlannedID(op.ID) {
				continue
			}
			newPatch.Operations = append(newPatch.Operations, tools.SubtaskOperation{
				Op:          op.Op,
				ID:          op.ID,
				AfterID:     nil,
				Title:       op.Title,
				Description: op.Description,
			})
		case tools.SubtaskOpModify:
			if isEmptyID(op.ID) || !isPlannedID(op.ID) {
				// Convert to ADD operation if ID doesn't exist
				if op.Title == "" || op.Description == "" {
					continue // Skip if missing required fields for ADD
				}
				newPatch.Operations = append(newPatch.Operations, tools.SubtaskOperation{
					Op:            tools.SubtaskOpAdd,
					ID:            nil,
					AfterID:       cleanAfterID(op.AfterID),
					Title:         op.Title,
					Description:   op.Description,
					Type:          op.Type,
					Evidence:      op.Evidence,
					BudgetSeconds: op.BudgetSeconds,
					DependsOn:     op.DependsOn,
					ParallelGroup: op.ParallelGroup,
					Unblocks:      op.Unblocks,
				})
			} else {
				// Keep as MODIFY for existing IDs
				// Note: AfterID is not used for modify operations (modify doesn't change position)
				newPatch.Operations = append(newPatch.Operations, tools.SubtaskOperation{
					Op:            tools.SubtaskOpModify,
					ID:            op.ID,
					AfterID:       nil, // Modify doesn't change position
					Title:         op.Title,
					Description:   op.Description,
					Type:          op.Type,
					Evidence:      op.Evidence,
					BudgetSeconds: op.BudgetSeconds,
					DependsOn:     op.DependsOn,
					ParallelGroup: op.ParallelGroup,
					Unblocks:      op.Unblocks,
				})
			}
		case tools.SubtaskOpReorder:
			if isEmptyID(op.ID) || !isPlannedID(op.ID) {
				continue
			}
			newPatch.Operations = append(newPatch.Operations, tools.SubtaskOperation{
				Op:          op.Op,
				ID:          cleanID(op.ID),
				AfterID:     cleanAfterID(op.AfterID),
				Title:       op.Title,
				Description: op.Description,
			})
		}
	}

	return newPatch
}
