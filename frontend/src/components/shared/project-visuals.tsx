import type { LucideIcon } from 'lucide-react';

import {
    Activity,
    Briefcase,
    Bug,
    Cloud,
    Code2,
    Database,
    Flag,
    Folder,
    Globe,
    Lock,
    Network,
    Server,
    Shield,
    Star,
    Target,
    Users,
} from 'lucide-react';

import type { ProjectFragmentFragment } from '@/graphql/types';

import { Badge } from '@/components/ui/badge';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';

export interface ProjectColorOption {
    hex: string;
    key: string;
    label: string;
}

export interface ProjectIconOption {
    Icon: LucideIcon;
    key: string;
    label: string;
}

export const PROJECT_COLORS: ProjectColorOption[] = [
    { hex: '#ef4444', key: 'red', label: 'Red' },
    { hex: '#f97316', key: 'orange', label: 'Orange' },
    { hex: '#f59e0b', key: 'amber', label: 'Amber' },
    { hex: '#22c55e', key: 'green', label: 'Green' },
    { hex: '#14b8a6', key: 'teal', label: 'Teal' },
    { hex: '#3b82f6', key: 'blue', label: 'Blue' },
    { hex: '#8b5cf6', key: 'violet', label: 'Violet' },
    { hex: '#ec4899', key: 'pink', label: 'Pink' },
    { hex: '#64748b', key: 'slate', label: 'Slate' },
];

export const PROJECT_ICONS: ProjectIconOption[] = [
    { Icon: Folder, key: 'folder', label: 'Folder' },
    { Icon: Target, key: 'target', label: 'Target' },
    { Icon: Shield, key: 'shield', label: 'Shield' },
    { Icon: Bug, key: 'bug', label: 'Bug' },
    { Icon: Network, key: 'network', label: 'Network' },
    { Icon: Cloud, key: 'cloud', label: 'Cloud' },
    { Icon: Server, key: 'server', label: 'Server' },
    { Icon: Database, key: 'database', label: 'Database' },
    { Icon: Globe, key: 'globe', label: 'Globe' },
    { Icon: Lock, key: 'lock', label: 'Lock' },
    { Icon: Code2, key: 'code', label: 'Code' },
    { Icon: Flag, key: 'flag', label: 'Flag' },
    { Icon: Star, key: 'star', label: 'Star' },
    { Icon: Users, key: 'users', label: 'Users' },
    { Icon: Briefcase, key: 'briefcase', label: 'Briefcase' },
    { Icon: Activity, key: 'activity', label: 'Activity' },
];

const DEFAULT_COLOR = '#64748b';
const DEFAULT_ICON = Folder;

export function ProjectBadge({
    className,
    compact,
    project,
}: {
    className?: string;
    compact?: boolean;
    project: ProjectFragmentFragment;
}) {
    if (compact) {
        return (
            <Tooltip>
                <TooltipTrigger asChild>
                    <span
                        aria-label={project.name}
                        className={cn(
                            'bg-background inline-flex size-5 items-center justify-center rounded-md border',
                            className,
                        )}
                    >
                        <ProjectIcon project={project} />
                    </span>
                </TooltipTrigger>
                <TooltipContent>{project.name}</TooltipContent>
            </Tooltip>
        );
    }

    return (
        <Badge
            className={cn('max-w-40 gap-1', className)}
            style={{ borderColor: `${projectColorHex(project.color)}66` }}
            variant="outline"
        >
            <ProjectIcon project={project} />
            <span className="truncate">{project.name}</span>
        </Badge>
    );
}

export function projectColorHex(color?: null | string): string {
    return PROJECT_COLORS.find((option) => option.key === color)?.hex ?? DEFAULT_COLOR;
}

export function ProjectIcon({
    className,
    project,
}: {
    className?: string;
    project?: null | { color?: null | string; icon?: null | string };
}) {
    const Icon = PROJECT_ICONS.find((option) => option.key === project?.icon)?.Icon ?? DEFAULT_ICON;

    return (
        <Icon
            className={cn('size-3.5 shrink-0', className)}
            style={{ color: projectColorHex(project?.color) }}
        />
    );
}
