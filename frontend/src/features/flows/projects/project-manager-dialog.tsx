import { ArrowDown, ArrowUp, Pencil, Plus, Trash, X } from 'lucide-react';
import { useState } from 'react';

import { PROJECT_COLORS, PROJECT_ICONS, ProjectIcon } from '@/components/shared/project-visuals';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';
import { useProjects } from '@/providers/projects-provider';

interface ProjectDraft {
    color: null | string;
    icon: null | string;
    name: string;
}

const defaultDraft = (): ProjectDraft => ({ color: 'blue', icon: 'folder', name: '' });

interface ProjectDraftFieldsProps {
    draft: ProjectDraft;
    onChange: (draft: ProjectDraft) => void;
    placeholder: string;
}

function ProjectColorPicker({ onChange, value }: { onChange: (value: string) => void; value: null | string }) {
    return (
        <div
            aria-label="Project color"
            className="flex flex-wrap items-center gap-1.5"
            role="group"
        >
            {PROJECT_COLORS.map((option) => (
                <button
                    aria-label={option.label}
                    aria-pressed={value === option.key}
                    className={cn(
                        'size-5 rounded-full border-2 transition-transform',
                        value === option.key ? 'border-foreground scale-110' : 'border-transparent',
                    )}
                    key={option.key}
                    onClick={() => onChange(option.key)}
                    style={{ backgroundColor: option.hex }}
                    title={option.label}
                    type="button"
                />
            ))}
        </div>
    );
}

function ProjectDraftFields({ draft, onChange, placeholder }: ProjectDraftFieldsProps) {
    return (
        <div className="flex flex-col gap-2">
            <Input
                aria-label="Project name"
                onChange={(event) => onChange({ ...draft, name: event.target.value })}
                placeholder={placeholder}
                value={draft.name}
            />
            <div className="flex flex-wrap items-start gap-4">
                <ProjectColorPicker
                    onChange={(color) => onChange({ ...draft, color })}
                    value={draft.color}
                />
                <ProjectIconPicker
                    onChange={(icon) => onChange({ ...draft, icon })}
                    value={draft.icon}
                />
            </div>
        </div>
    );
}

function ProjectIconPicker({ onChange, value }: { onChange: (value: string) => void; value: null | string }) {
    return (
        <div
            aria-label="Project icon"
            className="flex flex-wrap items-center gap-1"
            role="group"
        >
            {PROJECT_ICONS.map(({ Icon, key, label }) => (
                <button
                    aria-label={label}
                    aria-pressed={value === key}
                    className={cn(
                        'hover:bg-muted flex size-7 items-center justify-center rounded-md border transition-colors',
                        value === key ? 'border-primary bg-primary/10' : 'border-transparent',
                    )}
                    key={key}
                    onClick={() => onChange(key)}
                    title={label}
                    type="button"
                >
                    <Icon className="size-3.5" />
                </button>
            ))}
        </div>
    );
}

function ProjectManagerDialog({ onOpenChange, open }: { onOpenChange: (open: boolean) => void; open: boolean }) {
    const { createProject, deleteProject, projects, reorderProjects, updateProject } = useProjects();
    const [newDraft, setNewDraft] = useState<ProjectDraft>(defaultDraft);
    const [editingId, setEditingId] = useState<null | string>(null);
    const [editDraft, setEditDraft] = useState<ProjectDraft>(defaultDraft);
    const [deletingId, setDeletingId] = useState<null | string>(null);

    const handleCreate = async () => {
        if (!newDraft.name.trim()) {
            return;
        }

        const created = await createProject({
            color: newDraft.color,
            icon: newDraft.icon,
            name: newDraft.name.trim(),
        });

        if (created) {
            setNewDraft(defaultDraft());
        }
    };

    const handleUpdate = async () => {
        if (!editingId || !editDraft.name.trim()) {
            return;
        }

        const updated = await updateProject(editingId, {
            color: editDraft.color,
            icon: editDraft.icon,
            name: editDraft.name.trim(),
        });

        if (updated) {
            setEditingId(null);
        }
    };

    const handleDelete = async (projectId: string) => {
        const deleted = await deleteProject(projectId);

        if (deleted) {
            setDeletingId(null);
        }
    };

    const move = async (index: number, direction: -1 | 1) => {
        const target = index + direction;

        if (target < 0 || target >= projects.length) {
            return;
        }

        const ids = projects.map((project) => String(project.id));
        const moved = ids[index];

        if (!moved) {
            return;
        }

        ids.splice(index, 1);
        ids.splice(target, 0, moved);

        await reorderProjects(ids);
    };

    return (
        <Dialog
            onOpenChange={onOpenChange}
            open={open}
        >
            <DialogContent className="max-h-[85vh] max-w-2xl overflow-y-auto">
                <DialogHeader>
                    <DialogTitle>Projects</DialogTitle>
                    <DialogDescription>
                        Group flows by client, site or type. Projects are visible only to you.
                    </DialogDescription>
                </DialogHeader>

                <div className="flex flex-col gap-4">
                    <div className="flex flex-col gap-2 rounded-lg border p-3">
                        <div className="text-sm font-medium">New project</div>
                        <ProjectDraftFields
                            draft={newDraft}
                            onChange={setNewDraft}
                            placeholder="Project name (e.g. Client Acme or Web apps)"
                        />
                        <div className="flex justify-end">
                            <Button
                                disabled={!newDraft.name.trim()}
                                onClick={handleCreate}
                                size="sm"
                                type="button"
                            >
                                <Plus />
                                Create project
                            </Button>
                        </div>
                    </div>

                    {projects.length === 0 ? (
                        <p className="text-muted-foreground py-4 text-center text-sm">No projects yet.</p>
                    ) : (
                        <div className="flex flex-col gap-2">
                            {projects.map((project, index) => {
                                const projectId = String(project.id);
                                const isEditing = editingId === projectId;
                                const isDeleting = deletingId === projectId;

                                return (
                                    <div
                                        className="flex flex-col gap-2 rounded-lg border p-2"
                                        key={project.id}
                                    >
                                        {isEditing ? (
                                            <>
                                                <ProjectDraftFields
                                                    draft={editDraft}
                                                    onChange={setEditDraft}
                                                    placeholder="Project name"
                                                />
                                                <div className="flex justify-end gap-2">
                                                    <Button
                                                        onClick={() => setEditingId(null)}
                                                        size="sm"
                                                        type="button"
                                                        variant="ghost"
                                                    >
                                                        Cancel
                                                    </Button>
                                                    <Button
                                                        disabled={!editDraft.name.trim()}
                                                        onClick={handleUpdate}
                                                        size="sm"
                                                        type="button"
                                                    >
                                                        Save
                                                    </Button>
                                                </div>
                                            </>
                                        ) : isDeleting ? (
                                            <div className="flex flex-wrap items-center justify-between gap-2">
                                                <span className="text-sm">
                                                    Delete <strong>{project.name}</strong>? Flows stay, they just leave
                                                    this project.
                                                </span>
                                                <div className="flex gap-2">
                                                    <Button
                                                        onClick={() => setDeletingId(null)}
                                                        size="sm"
                                                        type="button"
                                                        variant="ghost"
                                                    >
                                                        <X />
                                                        Cancel
                                                    </Button>
                                                    <Button
                                                        onClick={() => handleDelete(projectId)}
                                                        size="sm"
                                                        type="button"
                                                        variant="destructive"
                                                    >
                                                        <Trash />
                                                        Delete
                                                    </Button>
                                                </div>
                                            </div>
                                        ) : (
                                            <div className="flex items-center gap-2">
                                                <div className="flex items-center gap-1">
                                                    <Button
                                                        aria-label={`Move ${project.name} up`}
                                                        disabled={index === 0}
                                                        onClick={() => move(index, -1)}
                                                        size="icon-sm"
                                                        title="Move up"
                                                        type="button"
                                                        variant="ghost"
                                                    >
                                                        <ArrowUp />
                                                    </Button>
                                                    <Button
                                                        aria-label={`Move ${project.name} down`}
                                                        disabled={index === projects.length - 1}
                                                        onClick={() => move(index, 1)}
                                                        size="icon-sm"
                                                        title="Move down"
                                                        type="button"
                                                        variant="ghost"
                                                    >
                                                        <ArrowDown />
                                                    </Button>
                                                </div>
                                                <ProjectIcon
                                                    className="size-4"
                                                    project={project}
                                                />
                                                <span className="min-w-0 flex-1 truncate font-medium">
                                                    {project.name}
                                                </span>
                                                <span className="text-muted-foreground text-xs">
                                                    {project.flowCount} {project.flowCount === 1 ? 'flow' : 'flows'}
                                                </span>
                                                <Button
                                                    aria-label={`Edit ${project.name}`}
                                                    onClick={() => {
                                                        setDeletingId(null);
                                                        setEditingId(projectId);
                                                        setEditDraft({
                                                            color: project.color ?? 'slate',
                                                            icon: project.icon ?? 'folder',
                                                            name: project.name,
                                                        });
                                                    }}
                                                    size="icon-sm"
                                                    title="Edit"
                                                    type="button"
                                                    variant="ghost"
                                                >
                                                    <Pencil />
                                                </Button>
                                                <Button
                                                    aria-label={`Delete ${project.name}`}
                                                    onClick={() => {
                                                        setEditingId(null);
                                                        setDeletingId(projectId);
                                                    }}
                                                    size="icon-sm"
                                                    title="Delete"
                                                    type="button"
                                                    variant="ghost"
                                                >
                                                    <Trash />
                                                </Button>
                                            </div>
                                        )}
                                    </div>
                                );
                            })}
                        </div>
                    )}
                </div>
            </DialogContent>
        </Dialog>
    );
}

export { ProjectManagerDialog };
