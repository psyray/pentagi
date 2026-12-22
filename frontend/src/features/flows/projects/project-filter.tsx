import { ChevronDown, FolderKanban } from 'lucide-react';

import type { ProjectFragmentFragment } from '@/graphql/types';

import { ProjectIcon } from '@/components/shared/project-visuals';
import { Button } from '@/components/ui/button';
import {
    DropdownMenu,
    DropdownMenuCheckboxItem,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuLabel,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';

import { UNGROUPED_PROJECT_FILTER } from './projects-filter';

interface ProjectFilterProps {
    onChange: (selectedIds: string[]) => void;
    projects: ProjectFragmentFragment[];
    selectedIds: string[];
}

function ProjectFilter({ onChange, projects, selectedIds }: ProjectFilterProps) {
    const selected = new Set(selectedIds);

    const toggle = (id: string, checked: boolean) => {
        const next = new Set(selectedIds);

        if (checked) {
            next.add(id);
        } else {
            next.delete(id);
        }

        onChange(Array.from(next));
    };

    const selectedNames = selectedIds
        .filter((id) => id !== UNGROUPED_PROJECT_FILTER)
        .map((id) => projects.find((project) => String(project.id) === id)?.name)
        .filter(Boolean) as string[];
    const hasUngrouped = selected.has(UNGROUPED_PROJECT_FILTER);

    let label = 'All projects';

    if (selectedIds.length === 1) {
        label = hasUngrouped ? 'No project' : (selectedNames[0] ?? 'All projects');
    } else if (selectedIds.length > 1) {
        label = `${selectedIds.length} projects`;
    }

    return (
        <DropdownMenu>
            <DropdownMenuTrigger asChild>
                <Button
                    aria-label="Filter flows by project"
                    className="max-w-56 gap-2"
                    size="sm"
                    variant="outline"
                >
                    <FolderKanban />
                    <span className="truncate">{label}</span>
                    <ChevronDown className="ml-auto" />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent
                align="start"
                className="max-h-96 w-64 overflow-y-auto"
            >
                <DropdownMenuLabel>Filter by project</DropdownMenuLabel>
                {projects.length === 0 && (
                    <div className="text-muted-foreground px-2 py-1.5 text-xs">No projects yet</div>
                )}
                {projects.map((project) => (
                    <DropdownMenuCheckboxItem
                        checked={selected.has(String(project.id))}
                        key={project.id}
                        onCheckedChange={(checked) => toggle(String(project.id), checked === true)}
                        onSelect={(event) => event.preventDefault()}
                    >
                        <ProjectIcon project={project} />
                        <span className="min-w-0 flex-1 truncate">{project.name}</span>
                        <span className="text-muted-foreground text-xs">{project.flowCount}</span>
                    </DropdownMenuCheckboxItem>
                ))}
                <DropdownMenuSeparator />
                <DropdownMenuCheckboxItem
                    checked={hasUngrouped}
                    onCheckedChange={(checked) => toggle(UNGROUPED_PROJECT_FILTER, checked === true)}
                    onSelect={(event) => event.preventDefault()}
                >
                    No project
                </DropdownMenuCheckboxItem>
                {selectedIds.length > 0 && (
                    <>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem onClick={() => onChange([])}>Clear filter</DropdownMenuItem>
                    </>
                )}
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

export { ProjectFilter };
