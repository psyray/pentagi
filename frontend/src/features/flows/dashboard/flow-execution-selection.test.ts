import { describe, expect, it } from 'vitest';

import type { SubtaskExecutionStatsFragmentFragment, TaskExecutionStatsFragmentFragment } from '@/graphql/types';

import { StatusType, ToolCallStatus } from '@/graphql/types';

import { countCompletedSubtasks, findActiveSubtask, selectRecentExecutionGroups } from './flow-execution-selection';

const subtask = (
    id: string,
    overrides: Partial<SubtaskExecutionStatsFragmentFragment> = {},
): SubtaskExecutionStatsFragmentFragment => ({
    agentTypes: [],
    budgetSeconds: null,
    createdAt: `2026-12-20T10:0${id}:00Z`,
    lastActivityAt: null,
    lastToolcallName: null,
    lastToolcallStatus: null,
    status: StatusType.Finished,
    subAgentsCount: 0,
    subtaskId: id,
    subtaskTitle: `Subtask ${id}`,
    totalCostIn: 0,
    totalCostOut: 0,
    totalDurationSeconds: 10,
    totalToolcallsCount: 1,
    totalToolcallsDurationSeconds: 2,
    totalUsageCacheIn: 0,
    totalUsageCacheOut: 0,
    totalUsageIn: 0,
    totalUsageOut: 0,
    type: 'recon',
    updatedAt: `2026-12-20T10:1${id}:00Z`,
    ...overrides,
});

const task = (
    id: string,
    subtasks: SubtaskExecutionStatsFragmentFragment[],
    overrides: Partial<TaskExecutionStatsFragmentFragment> = {},
): TaskExecutionStatsFragmentFragment => ({
    createdAt: `2026-12-20T10:0${id}:00Z`,
    status: StatusType.Finished,
    subAgentsCount: 0,
    subtasks,
    taskId: id,
    taskTitle: `Task ${id}`,
    totalCostIn: 0,
    totalCostOut: 0,
    totalDurationSeconds: 10,
    totalToolcallsCount: 1,
    totalToolcallsDurationSeconds: 2,
    totalUsageCacheIn: 0,
    totalUsageCacheOut: 0,
    totalUsageIn: 0,
    totalUsageOut: 0,
    updatedAt: `2026-12-20T10:1${id}:00Z`,
    ...overrides,
});

describe('flow execution details selection', () => {
    it('finds the running subtask and counts completed siblings', () => {
        const running = subtask('3', {
            lastToolcallName: 'terminal',
            lastToolcallStatus: ToolCallStatus.Running,
            status: StatusType.Running,
        });
        const activeTask = task('1', [subtask('1'), subtask('2', { status: StatusType.Failed }), running]);

        expect(findActiveSubtask([activeTask])).toEqual({ subtask: running, task: activeTask });
        expect(countCompletedSubtasks(activeTask)).toEqual({ completed: 2, total: 3 });
    });

    it('prioritises the active task and keeps only the last five subtasks', () => {
        const oldTask = task('1', [subtask('1'), subtask('2'), subtask('3'), subtask('4')]);
        const running = subtask('9', {
            status: StatusType.Running,
            updatedAt: '2026-12-20T11:00:00Z',
        });
        const activeTask = task('2', [subtask('7'), subtask('8'), running], {
            status: StatusType.Running,
        });

        const groups = selectRecentExecutionGroups([oldTask, activeTask], 5);

        expect(groups.map((group) => group.task.taskId)).toEqual(['2', '1']);
        // Active subtask first, then the rest of the active task, then the newest older task rows.
        expect(groups[0]?.subtasks.map((item) => item.subtaskId)).toEqual(['9', '8', '7']);
        expect(groups[1]?.subtasks.map((item) => item.subtaskId)).toEqual(['4', '3']);
    });

    it('returns nothing for an empty flow', () => {
        expect(selectRecentExecutionGroups([])).toEqual([]);
        expect(findActiveSubtask([])).toBeNull();
    });
});
