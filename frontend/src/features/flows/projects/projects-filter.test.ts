import { describe, expect, it } from 'vitest';

import type { ProjectFragmentFragment } from '@/graphql/types';
import type { Flow } from '@/providers/flows-provider';

import { StatusType } from '@/graphql/types';

import { filterFlowsByProjects, parseProjectFilter, UNGROUPED_PROJECT_FILTER } from './projects-filter';

const project = (id: string, name: string): ProjectFragmentFragment => ({
    color: 'blue',
    createdAt: '2026-12-20T10:00:00Z',
    flowCount: 1,
    icon: 'folder',
    id,
    name,
    position: 0,
    updatedAt: '2026-12-20T10:00:00Z',
    userId: '1',
});

const flow = (id: string, projects: ProjectFragmentFragment[]): Flow =>
    ({
        createdAt: '2026-12-20T10:00:00Z',
        id,
        projects,
        provider: { name: 'p', type: 'openai' },
        status: StatusType.Running,
        terminals: [],
        title: `Flow ${id}`,
        updatedAt: '2026-12-20T10:00:00Z',
        userId: '1',
    }) as Flow;

describe('projects filter', () => {
    it('parses repeated project params and the legacy comma list', () => {
        const params = new URLSearchParams('project=1&project=2&projects=2,3&project=');

        expect(parseProjectFilter(params)).toEqual(['1', '2', '3']);
        expect(parseProjectFilter(new URLSearchParams())).toEqual([]);
    });

    it('keeps flows in any selected project, or without project for the sentinel', () => {
        const alpha = project('1', 'Alpha');
        const beta = project('2', 'Beta');
        const flows = [flow('10', []), flow('11', [alpha]), flow('12', [beta]), flow('13', [alpha, beta])];

        expect(filterFlowsByProjects(flows, ['1']).map((item) => item.id)).toEqual(['11', '13']);
        expect(filterFlowsByProjects(flows, ['1', '2']).map((item) => item.id)).toEqual(['11', '12', '13']);
        expect(filterFlowsByProjects(flows, [UNGROUPED_PROJECT_FILTER]).map((item) => item.id)).toEqual(['10']);
        expect(filterFlowsByProjects(flows, [])).toHaveLength(4);
    });
});
