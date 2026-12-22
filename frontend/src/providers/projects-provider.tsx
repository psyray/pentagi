import { useApolloClient, useMutation, useQuery } from '@apollo/client/react';
import { createContext, type ReactNode, useCallback, useContext, useMemo } from 'react';
import { toast } from 'sonner';

import type { CreateProjectInput, ProjectFragmentFragment, UpdateProjectInput } from '@/graphql/types';

import {
    CreateProjectDocument,
    DeleteProjectDocument,
    ProjectsDocument,
    ReorderProjectsDocument,
    SetFlowProjectsDocument,
    UpdateProjectDocument,
} from '@/graphql/types';
import { Log } from '@/lib/log';
import { useUser } from '@/providers/user-provider';

interface ProjectsContextValue {
    createProject: (input: CreateProjectInput) => Promise<null | ProjectFragmentFragment>;
    deleteProject: (projectId: string) => Promise<boolean>;
    isLoading: boolean;
    projects: ProjectFragmentFragment[];
    reorderProjects: (projectIds: string[]) => Promise<boolean>;
    setFlowProjects: (flowId: string, projectIds: string[]) => Promise<boolean>;
    updateProject: (projectId: string, input: UpdateProjectInput) => Promise<null | ProjectFragmentFragment>;
}

const ProjectsContext = createContext<ProjectsContextValue | undefined>(undefined);

export function ProjectsProvider({ children }: { children: ReactNode }) {
    const { authInfo, isAuthenticated } = useUser();
    const client = useApolloClient();
    const shouldFetch = Boolean(authInfo && authInfo.type !== 'guest' && isAuthenticated());

    const { data, loading } = useQuery(ProjectsDocument, {
        fetchPolicy: 'cache-and-network',
        nextFetchPolicy: 'cache-and-network',
        skip: !shouldFetch,
    });

    const [createProjectMutation] = useMutation(CreateProjectDocument);
    const [updateProjectMutation] = useMutation(UpdateProjectDocument);
    const [deleteProjectMutation] = useMutation(DeleteProjectDocument);
    const [setFlowProjectsMutation] = useMutation(SetFlowProjectsDocument);
    const [reorderProjectsMutation] = useMutation(ReorderProjectsDocument);

    const createProject = useCallback(
        async (input: CreateProjectInput) => {
            try {
                const { data: result } = await createProjectMutation({ variables: { input } });

                await client.refetchQueries({ include: ['projects'] });

                return result?.createProject ?? null;
            } catch (error) {
                toast.error('Failed to create project', {
                    description: error instanceof Error ? error.message : undefined,
                });
                Log.error('Error creating project:', error);

                return null;
            }
        },
        [client, createProjectMutation],
    );

    const updateProject = useCallback(
        async (projectId: string, input: UpdateProjectInput) => {
            try {
                const { data: result } = await updateProjectMutation({
                    variables: { input, projectId },
                });

                await client.refetchQueries({ include: ['projects', 'flows'] });

                return result?.updateProject ?? null;
            } catch (error) {
                toast.error('Failed to update project', {
                    description: error instanceof Error ? error.message : undefined,
                });
                Log.error('Error updating project:', error);

                return null;
            }
        },
        [client, updateProjectMutation],
    );

    const deleteProject = useCallback(
        async (projectId: string) => {
            try {
                await deleteProjectMutation({ variables: { projectId } });
                await client.refetchQueries({ include: ['projects', 'flows'] });

                return true;
            } catch (error) {
                toast.error('Failed to delete project', {
                    description: error instanceof Error ? error.message : undefined,
                });
                Log.error('Error deleting project:', error);

                return false;
            }
        },
        [client, deleteProjectMutation],
    );

    const setFlowProjects = useCallback(
        async (flowId: string, projectIds: string[]) => {
            try {
                await setFlowProjectsMutation({ variables: { flowId, projectIds } });
                await client.refetchQueries({ include: ['projects', 'flows'] });

                return true;
            } catch (error) {
                toast.error('Failed to update flow projects', {
                    description: error instanceof Error ? error.message : undefined,
                });
                Log.error('Error updating flow projects:', error);

                return false;
            }
        },
        [client, setFlowProjectsMutation],
    );

    const reorderProjects = useCallback(
        async (projectIds: string[]) => {
            try {
                await reorderProjectsMutation({ variables: { projectIds } });
                await client.refetchQueries({ include: ['projects'] });

                return true;
            } catch (error) {
                toast.error('Failed to reorder projects', {
                    description: error instanceof Error ? error.message : undefined,
                });
                Log.error('Error reordering projects:', error);

                return false;
            }
        },
        [client, reorderProjectsMutation],
    );

    const projects = useMemo(() => data?.projects ?? [], [data?.projects]);
    const isLoading = loading && !data;

    const value = useMemo(
        () => ({
            createProject,
            deleteProject,
            isLoading,
            projects,
            reorderProjects,
            setFlowProjects,
            updateProject,
        }),
        [createProject, deleteProject, isLoading, projects, reorderProjects, setFlowProjects, updateProject],
    );

    return <ProjectsContext.Provider value={value}>{children}</ProjectsContext.Provider>;
}

export function useProjects() {
    const context = useContext(ProjectsContext);

    if (context === undefined) {
        throw new Error('useProjects must be used within ProjectsProvider');
    }

    return context;
}
