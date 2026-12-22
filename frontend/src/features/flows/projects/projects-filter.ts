import type { Flow } from '@/providers/flows-provider';

export const UNGROUPED_PROJECT_FILTER = 'none';

export function filterFlowsByProjects(flows: Flow[], selectedProjectIds: string[]): Flow[] {
    if (selectedProjectIds.length === 0) {
        return flows;
    }

    const includesUngrouped = selectedProjectIds.includes(UNGROUPED_PROJECT_FILTER);
    const projectIds = new Set(selectedProjectIds.filter((id) => id !== UNGROUPED_PROJECT_FILTER));

    return flows.filter((flow) => {
        const projects = flow.projects ?? [];

        if (includesUngrouped && projects.length === 0) {
            return true;
        }

        return projects.some((project) => projectIds.has(String(project.id)));
    });
}

export function parseProjectFilter(searchParams: URLSearchParams): string[] {
    const values = searchParams.getAll('project').filter(Boolean);
    const legacy = searchParams.get('projects');

    if (legacy) {
        values.push(...legacy.split(',').filter(Boolean));
    }

    return Array.from(new Set(values));
}
