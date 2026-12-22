import { getReturnUrlParam } from '@/lib/utils/auth';

// Build URLs from here instead of hardcoding route strings.

function withQuery(path: string, params: Record<string, string | undefined>): string {
    const search = new URLSearchParams();

    for (const [key, value] of Object.entries(params)) {
        if (value != null) {
            search.set(key, value);
        }
    }

    const query = search.toString();

    return query ? `${path}?${query}` : path;
}

export const routes = {
    dashboard: '/dashboard',

    flow: (id: number | string, { tab }: { tab?: string } = {}) => withQuery(`/flows/${id}`, { tab }),
    flowAutomation: (id: number | string, subtaskId?: number | string) =>
        withQuery(`/flows/${id}`, { subtask: subtaskId != null ? String(subtaskId) : undefined, tab: 'automation' }),
    flowReport: (id: number | string) => `/flows/${id}/report`,
    flowReportDocument: (flowId: number | string, reportId: number | string) => `/flows/${flowId}/reports/${reportId}`,
    flows: '/flows',

    knowledge: (id: number | string) => `/knowledges/${id}`,
    knowledges: '/knowledges',

    login: (fromPath?: string) => `/login${fromPath ? getReturnUrlParam(fromPath) : ''}`,
    newFlow: '/flows/new',
    newKnowledge: '/knowledges/new',
    newSkill: '/skills/new',
    newTemplate: '/templates/new',
    oauthResult: '/oauth/result',
    report: (reportId: number | string) => `/reports/${reportId}`,
    reports: '/reports',
    resources: '/resources',

    root: '/',
    settings: {
        account: '/settings/account',
        apiTokens: '/settings/api-tokens',
        newProvider: ({ id, type }: { id?: string; type?: string } = {}) =>
            withQuery('/settings/providers/new', { id, type }),
        prompt: (name: string) => `/settings/prompts/${name}`,
        prompts: '/settings/prompts',
        provider: (id: string) => `/settings/providers/${id}`,
        providers: '/settings/providers',
        reportTemplates: '/settings/report-templates',
        root: '/settings',
    },

    skill: (idOrSlug: number | string) => `/skills/${idOrSlug}`,
    skills: '/skills',

    template: (id: number | string) => `/templates/${id}`,

    templates: '/templates',
} as const;
