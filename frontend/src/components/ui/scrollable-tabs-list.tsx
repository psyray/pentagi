import type { ReactNode } from 'react';

import { ScrollArea, ScrollBar } from '@/components/ui/scroll-area';
import { TabsList } from '@/components/ui/tabs';
import { cn } from '@/lib/utils';

interface ScrollableTabsListProps {
    children: ReactNode;
    className?: string;
}

/**
 * A horizontal tab strip that scrolls instead of clipping when the triggers
 * overflow the viewport (mobile, narrow split panes). The visible scrollbar
 * matches the one used by the flow detail panels.
 */
function ScrollableTabsList({ children, className }: ScrollableTabsListProps) {
    return (
        <div className={cn('max-w-full', className)}>
            <ScrollArea className="w-full pb-3">
                <TabsList className="flex w-fit">{children}</TabsList>
                <ScrollBar orientation="horizontal" />
            </ScrollArea>
        </div>
    );
}

export { ScrollableTabsList };
