import type { SubtaskExecutionStatsFragmentFragment, TaskExecutionStatsFragmentFragment } from '@/graphql/types';

import { StatusType } from '@/graphql/types';

export interface ActiveExecution {
    subtask: SubtaskExecutionStatsFragmentFragment;
    task: TaskExecutionStatsFragmentFragment;
}

export interface ExecutionGroup {
    subtasks: SubtaskExecutionStatsFragmentFragment[];
    task: TaskExecutionStatsFragmentFragment;
}

const updatedAtValue = (value: string): number => {
    const parsed = Date.parse(value);

    return Number.isNaN(parsed) ? 0 : parsed;
};

// Newer first, subtask id as a deterministic tiebreaker.
const byRecency = (a: SubtaskExecutionStatsFragmentFragment, b: SubtaskExecutionStatsFragmentFragment): number => {
    const timeDiff = updatedAtValue(b.updatedAt) - updatedAtValue(a.updatedAt);

    if (timeDiff !== 0) {
        return timeDiff;
    }

    return Number(b.subtaskId) - Number(a.subtaskId);
};

const sortSubtasks = (subtasks: SubtaskExecutionStatsFragmentFragment[]) =>
    [...subtasks].sort((a, b) => {
        const aRunning = a.status === StatusType.Running ? 1 : 0;
        const bRunning = b.status === StatusType.Running ? 1 : 0;

        if (aRunning !== bRunning) {
            return bRunning - aRunning;
        }

        return byRecency(a, b);
    });

export function countCompletedSubtasks(task: TaskExecutionStatsFragmentFragment): { completed: number; total: number } {
    const total = task.subtasks.length;
    const completed = task.subtasks.filter(
        (subtask) => subtask.status === StatusType.Finished || subtask.status === StatusType.Failed,
    ).length;

    return { completed, total };
}

export function findActiveSubtask(tasks: TaskExecutionStatsFragmentFragment[]): ActiveExecution | null {
    let active: ActiveExecution | null = null;

    for (const task of tasks) {
        for (const subtask of task.subtasks) {
            if (subtask.status !== StatusType.Running) {
                continue;
            }

            if (!active || byRecency(subtask, active.subtask) < 0) {
                active = { subtask, task };
            }
        }
    }

    return active;
}

/**
 * Selects the last `limit` agent tasks (subtasks) grouped under their task.
 * The task currently executing is served first so the ongoing work is never
 * pushed out by completed history.
 */
export function selectRecentExecutionGroups(tasks: TaskExecutionStatsFragmentFragment[], limit = 5): ExecutionGroup[] {
    if (limit <= 0) {
        return [];
    }

    const active = findActiveSubtask(tasks);
    const activeTaskId =
        active?.task.taskId ?? tasks.find((task) => task.status === StatusType.Running)?.taskId ?? null;

    const latestActivity = (task: TaskExecutionStatsFragmentFragment): string => {
        const sorted = sortSubtasks(task.subtasks);

        return sorted[0]?.updatedAt ?? task.updatedAt;
    };

    const orderedTasks = [...tasks].sort((a, b) => {
        const aActive = a.taskId === activeTaskId ? 1 : 0;
        const bActive = b.taskId === activeTaskId ? 1 : 0;

        if (aActive !== bActive) {
            return bActive - aActive;
        }

        const aRunning = a.status === StatusType.Running ? 1 : 0;
        const bRunning = b.status === StatusType.Running ? 1 : 0;

        if (aRunning !== bRunning) {
            return bRunning - aRunning;
        }

        const timeDiff = updatedAtValue(latestActivity(b)) - updatedAtValue(latestActivity(a));

        if (timeDiff !== 0) {
            return timeDiff;
        }

        return Number(b.taskId) - Number(a.taskId);
    });

    const groups: ExecutionGroup[] = [];
    let remaining = limit;

    for (const task of orderedTasks) {
        if (remaining <= 0) {
            break;
        }

        const subtasks = sortSubtasks(task.subtasks).slice(0, remaining);

        if (subtasks.length === 0) {
            continue;
        }

        groups.push({ subtasks, task });
        remaining -= subtasks.length;
    }

    return groups;
}
