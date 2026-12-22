import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it } from 'vitest';

import type { SubtaskExecutionStatsFragmentFragment, TaskExecutionStatsFragmentFragment } from '@/graphql/types';

import { TooltipProvider } from '@/components/ui/tooltip';
import { AgentType, StatusType, ToolCallStatus } from '@/graphql/types';

import { FlowExecutionDetails } from './flow-execution-details';

const subtask = (
    id: string,
    overrides: Partial<SubtaskExecutionStatsFragmentFragment> = {},
): SubtaskExecutionStatsFragmentFragment => ({
    agentTypes: [AgentType.Pentester],
    budgetSeconds: 300,
    createdAt: '2026-12-20T10:00:00Z',
    lastActivityAt: '2026-12-20T10:01:00Z',
    lastToolcallName: 'terminal',
    lastToolcallStatus: ToolCallStatus.Running,
    status: StatusType.Running,
    subAgentsCount: 0,
    subtaskId: id,
    subtaskTitle: `Subtask ${id}`,
    totalCostIn: 0,
    totalCostOut: 0,
    totalDurationSeconds: 12,
    totalToolcallsCount: 3,
    totalToolcallsDurationSeconds: 4,
    totalUsageCacheIn: 0,
    totalUsageCacheOut: 0,
    totalUsageIn: 0,
    totalUsageOut: 0,
    type: 'web-testing',
    updatedAt: '2026-12-20T10:01:00Z',
    ...overrides,
});

const task: TaskExecutionStatsFragmentFragment = {
    createdAt: '2026-12-20T10:00:00Z',
    status: StatusType.Running,
    subAgentsCount: 0,
    subtasks: [subtask('9')],
    taskId: '1',
    taskTitle: 'Running task',
    totalCostIn: 0,
    totalCostOut: 0,
    totalDurationSeconds: 12,
    totalToolcallsCount: 3,
    totalToolcallsDurationSeconds: 4,
    totalUsageCacheIn: 0,
    totalUsageCacheOut: 0,
    totalUsageIn: 0,
    totalUsageOut: 0,
    updatedAt: '2026-12-20T10:01:00Z',
};

describe('FlowExecutionDetails', () => {
    it('highlights the running subtask, shows its last tool, and links to Automation', () => {
        render(
            <TooltipProvider>
                <MemoryRouter>
                    <FlowExecutionDetails
                        flowId="42"
                        tasks={[task]}
                    />
                </MemoryRouter>
            </TooltipProvider>,
        );

        expect(screen.getByText('In progress')).toBeInTheDocument();
        expect(screen.getByText('0 of 1 subtasks')).toBeInTheDocument();

        const link = screen.getByRole('link', { name: 'Open Subtask 9 in Automation' });

        expect(link).toHaveAttribute('href', '/flows/42?subtask=9&tab=automation');
        expect(link).toHaveTextContent('Web testing');
        expect(link).toHaveTextContent('terminal');
        expect(link).toHaveTextContent('Running');
    });

    it('explains when the flow has no task yet', () => {
        render(
            <TooltipProvider>
                <MemoryRouter>
                    <FlowExecutionDetails
                        flowId="42"
                        tasks={[]}
                    />
                </MemoryRouter>
            </TooltipProvider>,
        );

        expect(screen.getByText('No agent tasks yet.')).toBeInTheDocument();
    });
});
