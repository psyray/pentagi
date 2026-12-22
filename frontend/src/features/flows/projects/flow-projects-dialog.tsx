import { Plus } from 'lucide-react';
import { useState } from 'react';

import type { Flow } from '@/providers/flows-provider';

import { ProjectIcon } from '@/components/shared/project-visuals';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { useProjects } from '@/providers/projects-provider';

interface FlowProjectsDialogProps {
    flow: Flow | null;
    onClose: () => void;
}

function FlowProjectsDialog({ flow, onClose }: FlowProjectsDialogProps) {
    return (
        <Dialog
            onOpenChange={(open) => {
                if (!open) {
                    onClose();
                }
            }}
            open={flow !== null}
        >
            <DialogContent className="max-h-[85vh] max-w-lg overflow-y-auto">
                {flow && (
                    <FlowProjectsDialogBody
                        flow={flow}
                        key={flow.id}
                        onClose={onClose}
                    />
                )}
            </DialogContent>
        </Dialog>
    );
}

function FlowProjectsDialogBody({ flow, onClose }: { flow: Flow; onClose: () => void }) {
    const { createProject, projects, setFlowProjects } = useProjects();
    const [selected, setSelected] = useState<Set<string>>(
        () => new Set((flow.projects ?? []).map((project) => String(project.id))),
    );
    const [newName, setNewName] = useState('');
    const [isSaving, setIsSaving] = useState(false);
    const [isCreating, setIsCreating] = useState(false);

    const toggle = (projectId: string, checked: boolean) => {
        setSelected((previous) => {
            const next = new Set(previous);

            if (checked) {
                next.add(projectId);
            } else {
                next.delete(projectId);
            }

            return next;
        });
    };

    const handleCreate = async () => {
        const name = newName.trim();

        if (!name) {
            return;
        }

        setIsCreating(true);

        try {
            const created = await createProject({ color: 'blue', icon: 'folder', name });

            if (created) {
                setSelected((previous) => new Set(previous).add(String(created.id)));
                setNewName('');
            }
        } finally {
            setIsCreating(false);
        }
    };

    const handleSave = async () => {
        setIsSaving(true);

        try {
            const saved = await setFlowProjects(String(flow.id), Array.from(selected));

            if (saved) {
                onClose();
            }
        } finally {
            setIsSaving(false);
        }
    };

    return (
        <>
            <DialogHeader>
                <DialogTitle>Projects</DialogTitle>
                <DialogDescription>
                    Assign <strong>{flow.title || `Flow #${flow.id}`}</strong> to one or more projects.
                </DialogDescription>
            </DialogHeader>

            <div className="flex flex-col gap-3">
                <div className="flex max-h-64 flex-col gap-1 overflow-y-auto">
                    {projects.length === 0 ? (
                        <p className="text-muted-foreground py-3 text-center text-sm">No projects yet.</p>
                    ) : (
                        projects.map((project) => {
                            const projectId = String(project.id);
                            const checked = selected.has(projectId);

                            return (
                                <div
                                    className="hover:bg-muted/50 flex items-center gap-2 rounded-md px-2 py-1.5"
                                    key={project.id}
                                >
                                    <Checkbox
                                        aria-label={`Assign to ${project.name}`}
                                        checked={checked}
                                        id={`flow-project-${project.id}`}
                                        onCheckedChange={(value) => toggle(projectId, value === true)}
                                    />
                                    <label
                                        className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-sm"
                                        htmlFor={`flow-project-${project.id}`}
                                    >
                                        <ProjectIcon
                                            className="size-4"
                                            project={project}
                                        />
                                        <span className="min-w-0 flex-1 truncate">{project.name}</span>
                                        <span className="text-muted-foreground text-xs">{project.flowCount}</span>
                                    </label>
                                </div>
                            );
                        })
                    )}
                </div>

                <div className="flex items-center gap-2">
                    <Input
                        aria-label="New project name"
                        onChange={(event) => setNewName(event.target.value)}
                        onKeyDown={(event) => {
                            if (event.key === 'Enter') {
                                event.preventDefault();
                                void handleCreate();
                            }
                        }}
                        placeholder="New project..."
                        value={newName}
                    />
                    <Button
                        disabled={!newName.trim() || isCreating}
                        onClick={handleCreate}
                        type="button"
                        variant="outline"
                    >
                        <Plus />
                        Add
                    </Button>
                </div>
            </div>

            <DialogFooter>
                <Button
                    disabled={isSaving}
                    onClick={onClose}
                    type="button"
                    variant="ghost"
                >
                    Cancel
                </Button>
                <Button
                    disabled={isSaving}
                    onClick={handleSave}
                    type="button"
                >
                    {isSaving ? 'Saving...' : 'Save'}
                </Button>
            </DialogFooter>
        </>
    );
}

export { FlowProjectsDialog };
