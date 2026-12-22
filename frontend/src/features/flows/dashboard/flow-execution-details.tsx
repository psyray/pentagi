import { formatDistanceToNow } from 'date-fns';
import { Clock, Terminal, Wrench } from 'lucide-react';
import { Link } from 'react-router-dom';

import type {
    AgentType,
    SubtaskExecutionStatsFragmentFragment,
    TaskExecutionStatsFragmentFragment,
} from '@/graphql/types';

import { FlowStatusIcon } from '@/components/icons/flow-status-icon';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Spinner } from '@/components/ui/spinner';
import FlowAgentIcon from '@/features/flows/agents/flow-agent-icon';
import { StatusType, ToolCallStatus } from '@/graphql/types';
import { routes } from '@/lib/routes';
import { cn } from '@/lib/utils';
import { formatDuration, formatName, formatNumber } from '@/lib/utils/format';

import { countCompletedSubtasks, findActiveSubtask, selectRecentExecutionGroups } from './flow-execution-selection';

export const FLOW_EXECUTION_DETAILS_TITLE = 'Flow Execution Details';
export const FLOW_EXECUTION_DETAILS_DESCRIPTION = 'Current agent work and the last five tasks executed';

const humanize = (value: string): string => formatName(value.replaceAll('-', ' '));

const relativeUpdate = (value: string): string => {
    const parsed = new Date(value);

    if (Number.isNaN(parsed.getTime())) {
        return '';
    }

    return formatDistanceToNow(parsed, { addSuffix: true });
};

/** Compact single-line summary of the running subtask, for collapsed flow rows. */
export function FlowExecutionCurrentLine({ tasks }: { tasks: TaskExecutionStatsFragmentFragment[] }) {
    const active = findActiveSubtask(tasks);

    if (!active) {
        return null;
    }

    return (
        <div className="text-muted-foreground mt-0.5 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-xs">
            <FlowStatusIcon
                className="size-3"
                status={active.subtask.status}
            />
            <span className="text-foreground min-w-0 truncate">{active.subtask.subtaskTitle}</span>
            <ExecutionAgentIcons agentTypes={active.subtask.agentTypes} />
            <ExecutionLastTool
                name={active.subtask.lastToolcallName}
                status={active.subtask.lastToolcallStatus}
            />
        </div>
    );
}

/**
 * Shared execution view used by both dashboards: the active task progress, then
 * the last five agent tasks grouped under their task. Each row deep-links to the
 * matching subtask in the Automation tab.
 */
export function FlowExecutionDetails({
    className,
    flowId,
    tasks,
}: {
    className?: string;
    flowId: number | string;
    tasks: TaskExecutionStatsFragmentFragment[];
}) {
    const active = findActiveSubtask(tasks);
    const groups = selectRecentExecutionGroups(tasks);

    if (tasks.length === 0 || groups.length === 0) {
        return <p className={cn('text-muted-foreground py-6 text-center text-sm', className)}>No agent tasks yet.</p>;
    }

    const progress = active ? countCompletedSubtasks(active.task) : null;

    return (
        <div className={cn('flex flex-col gap-2', className)}>
            {active && progress && (
                <div className="border-primary/30 bg-primary/5 flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border px-3 py-2 text-xs">
                    <FlowStatusIcon
                        className="size-3"
                        status={active.subtask.status}
                    />
                    <span className="text-muted-foreground">In progress</span>
                    <span className="min-w-0 flex-1 truncate font-medium">{active.task.taskTitle}</span>
                    <span className="text-muted-foreground">
                        {progress.completed} of {progress.total} subtasks
                    </span>
                </div>
            )}
            {groups.map((group) => (
                <div
                    className="flex flex-col gap-0.5"
                    key={group.task.taskId}
                >
                    <div className="text-muted-foreground flex items-center gap-2 px-3 py-1 text-xs">
                        <FlowStatusIcon
                            className="size-3"
                            status={group.task.status}
                            tooltip={formatName(group.task.status)}
                        />
                        <span className="min-w-0 flex-1 truncate font-medium">
                            {group.task.taskTitle || `Task #${group.task.taskId}`}
                        </span>
                        <span className="flex shrink-0 items-center gap-1">
                            <Clock className="size-3" />
                            {formatDuration(group.task.totalDurationSeconds)}
                        </span>
                        <span className="flex shrink-0 items-center gap-1">
                            <Wrench className="size-3" />
                            {formatNumber(group.task.totalToolcallsCount)}
                        </span>
                    </div>
                    <div className="ml-7 flex flex-col gap-0.5 border-l pl-1">
                        {group.subtasks.map((subtask) => (
                            <ExecutionSubtaskRow
                                flowId={flowId}
                                highlighted={subtask.status === StatusType.Running}
                                key={subtask.subtaskId}
                                subtask={subtask}
                            />
                        ))}
                    </div>
                </div>
            ))}
        </div>
    );
}

export function FlowExecutionDetailsCard({
    className,
    flowId,
    loading,
    tasks,
}: {
    className?: string;
    flowId: number | string;
    loading?: boolean;
    tasks: TaskExecutionStatsFragmentFragment[];
}) {
    return (
        <Card className={className}>
            <CardHeader>
                <CardTitle>{FLOW_EXECUTION_DETAILS_TITLE}</CardTitle>
                <CardDescription>{FLOW_EXECUTION_DETAILS_DESCRIPTION}</CardDescription>
            </CardHeader>
            <CardContent>
                {loading ? (
                    <div className="flex items-center justify-center py-8">
                        <Spinner
                            className="text-muted-foreground size-6"
                            variant="circle"
                        />
                    </div>
                ) : (
                    <FlowExecutionDetails
                        flowId={flowId}
                        tasks={tasks}
                    />
                )}
            </CardContent>
        </Card>
    );
}

function ExecutionAgentIcons({ agentTypes }: { agentTypes: Array<AgentType> }) {
    if (agentTypes.length === 0) {
        return null;
    }

    const shown = agentTypes.slice(0, 4);
    const hidden = agentTypes.length - shown.length;

    return (
        <span
            aria-label={agentTypes.map(humanize).join(', ')}
            className="inline-flex items-center gap-1"
        >
            {shown.map((agentType) => (
                <FlowAgentIcon
                    key={agentType}
                    tooltip={agentType}
                    type={agentType}
                />
            ))}
            {hidden > 0 && <span className="text-[10px]">+{hidden}</span>}
        </span>
    );
}

function ExecutionLastTool({ name, status }: { name?: null | string; status?: null | ToolCallStatus }) {
    if (!name) {
        return null;
    }

    return (
        <span className="text-muted-foreground inline-flex min-w-0 items-center gap-1 text-xs">
            <Terminal className="size-3 shrink-0" />
            <span className="max-w-40 truncate font-mono">{name}</span>
            {status && <span className="shrink-0 opacity-70">· {formatName(status)}</span>}
        </span>
    );
}

function ExecutionSubtaskRow({
    flowId,
    highlighted,
    subtask,
}: {
    flowId: number | string;
    highlighted?: boolean;
    subtask: SubtaskExecutionStatsFragmentFragment;
}) {
    const updated = relativeUpdate(subtask.updatedAt);

    return (
        <Link
            aria-label={`Open ${subtask.subtaskTitle} in Automation`}
            className={cn(
                'hover:bg-muted/50 focus-visible:ring-ring flex items-center gap-3 rounded-lg px-3 py-1.5 text-sm transition-colors focus-visible:ring-2 focus-visible:outline-none',
                highlighted && 'bg-primary/5 ring-primary/25 ring-1',
            )}
            to={routes.flowAutomation(flowId, subtask.subtaskId)}
        >
            <FlowStatusIcon
                className="size-4"
                status={subtask.status}
                tooltip={formatName(subtask.status)}
            />
            <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                    <span className={cn('truncate', highlighted && 'font-semibold')}>{subtask.subtaskTitle}</span>
                    {subtask.type && (
                        <Badge
                            className="text-[10px]"
                            variant="outline"
                        >
                            {humanize(subtask.type)}
                        </Badge>
                    )}
                </div>
                <div className="text-muted-foreground mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs">
                    <ExecutionAgentIcons agentTypes={subtask.agentTypes} />
                    <ExecutionLastTool
                        name={subtask.lastToolcallName}
                        status={subtask.lastToolcallStatus}
                    />
                    {updated && <span className="ml-auto whitespace-nowrap">{updated}</span>}
                </div>
            </div>
            <div className="text-muted-foreground flex shrink-0 items-center gap-3 text-xs">
                <span className="flex items-center gap-1">
                    <Clock className="size-3" />
                    {formatDuration(subtask.totalDurationSeconds)}
                </span>
                <span className="flex items-center gap-1">
                    <Wrench className="size-3" />
                    {formatNumber(subtask.totalToolcallsCount)}
                </span>
            </div>
        </Link>
    );
}
