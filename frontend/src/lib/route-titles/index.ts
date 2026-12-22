import type { ComponentType } from 'react';

import {
    FlowDocument,
    FlowReportsDocument,
    FlowTemplateDocument,
    KnowledgeDocumentDocument,
    ReportRowDocument,
    SettingsProvidersDocument,
    SkillDocument,
} from '@/graphql/types';

import { apolloTitle } from './apollo-title';
import { formatPromptId } from './format-prompt-id';
import { type RouteParams } from './render-title';

export interface RouteTitleHandle {
    title: TitleResolver;
}

/**
 * A `handle.title` value can be one of three forms:
 *   - `string` — fully static, known at build time.
 *   - `(params) => string` — derived synchronously from URL params.
 *   - `ComponentType<{ params }>` — reactive (e.g. subscribes to Apollo
 *     cache for resource-driven titles). Must be produced by `apolloTitle()`
 *     so the marker it attaches lets `DocumentTitle` distinguish a component
 *     from a `(params) => string` resolver at runtime. A hand-rolled component
 *     function will be misdetected as a resolver and called with raw params —
 *     always route reactive titles through `apolloTitle()`.
 */
export type TitleResolver = ((params: RouteParams) => string) | ComponentType<{ params: RouteParams }> | string;

/**
 * Single source of truth for every route's document `<title>`. `app.tsx`
 * imports nothing from Apollo for title purposes — it only spreads handles
 * from this registry onto the matching <Route>.
 */
export const routeTitles = {
    account: { title: 'Account' },
    apiTokens: { title: 'API Tokens' },
    dashboard: { title: 'Dashboard' },
    flow: {
        title: apolloTitle({
            document: FlowDocument,
            select: (data, { flowId }) =>
                data?.flow?.title && flowId ? `Flow #${flowId} — ${data.flow.title}` : 'Flow',
            variables: ({ flowId }) => (flowId ? { id: flowId } : null),
        }),
    },
    flowReport: { title: 'Flow report' },
    flowReportDocument: {
        title: apolloTitle({
            document: FlowReportsDocument,
            select: (data, { reportId }) =>
                // GraphQL `ID` arrives as an integer while the route param is a string.
                data?.reports?.find((report) => String(report.id) === String(reportId))?.title || 'Report',
            variables: ({ flowId }) => (flowId ? { flowId } : null),
        }),
    },
    flows: { title: 'Flows' },
    knowledge: {
        title: apolloTitle({
            document: KnowledgeDocumentDocument,
            select: (data, { knowledgeId }) =>
                knowledgeId === 'new' ? 'New knowledge' : data?.knowledgeDocument?.question || 'Knowledge',
            variables: ({ knowledgeId }) => (!knowledgeId || knowledgeId === 'new' ? null : { id: knowledgeId }),
        }),
    },
    knowledges: { title: 'Knowledges' },
    login: { title: 'Login' },
    newFlow: { title: 'New flow' },
    newSkill: { title: 'New skill' },
    oauth: { title: 'OAuth' },
    prompt: {
        title: (params: RouteParams) => (params.promptId ? formatPromptId(params.promptId) : 'Prompt'),
    },
    prompts: { title: 'Prompts' },

    provider: {
        title: apolloTitle({
            document: SettingsProvidersDocument,
            select: (data, { providerId }) => {
                if (providerId === 'new') {
                    return 'New provider';
                }

                const provider = data?.settingsProviders.userDefined?.find(
                    (candidate) => String(candidate.id) === providerId,
                );

                return provider?.name || 'Provider';
            },
            variables: ({ providerId }) => (providerId === 'new' ? null : {}),
        }),
    },

    providers: { title: 'Providers' },

    report: {
        title: apolloTitle({
            document: ReportRowDocument,
            select: (data) => data?.report?.title || 'Report',
            variables: ({ reportId }) => (reportId ? { reportId } : null),
        }),
    },

    reports: { title: 'Reports' },

    reportTemplates: { title: 'Report templates' },

    resources: { title: 'Resources' },

    skill: {
        title: apolloTitle({
            document: SkillDocument,
            select: (data, { skillId }) => (skillId === 'new' ? 'New skill' : data?.skill?.title || 'Skill'),
            variables: ({ skillId }) => (!skillId || skillId === 'new' ? null : { idOrSlug: skillId }),
        }),
    },

    skills: { title: 'Skills' },

    template: {
        title: apolloTitle({
            document: FlowTemplateDocument,
            select: (data, { templateId }) =>
                templateId === 'new' ? 'New template' : data?.flowTemplate?.title || 'Template',
            variables: ({ templateId }) => (!templateId || templateId === 'new' ? null : { templateId }),
        }),
    },

    templates: { title: 'Templates' },
} as const satisfies Record<string, RouteTitleHandle>;
