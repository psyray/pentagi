import { ArrowDown } from 'lucide-react';
import { useEffect, useImperativeHandle, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useTheme } from '@/hooks/use-theme';
import { cn } from '@/lib/utils';

import { processLog } from './terminal-sanitizer';
import { useTerminalSearch } from './use-terminal-search';
import { useXterm } from './use-xterm';

interface TerminalProps {
    className?: string;
    logs: string[];
    searchValue?: string;
}

interface TerminalRef {
    findNext: () => void;
    findPrevious: () => void;
}

function Terminal({
    className,
    logs,
    ref,
    searchValue,
}: TerminalProps & { ref?: React.RefObject<null | TerminalRef> }) {
    const { theme } = useTheme();
    const { clear, containerRef, isAtBottom, isReady, scrollToBottom, searchAddon, write } = useXterm({ theme });
    const { findNext, findPrevious } = useTerminalSearch(searchAddon, isReady, searchValue, theme);

    const renderedLogsRef = useRef<string[]>([]);
    const [unseenLines, setUnseenLines] = useState(0);

    useImperativeHandle(ref, () => ({ findNext, findPrevious }), [findNext, findPrevious]);

    if (isAtBottom && unseenLines !== 0) {
        setUnseenLines(0);
    }

    useEffect(() => {
        if (!isReady) {
            return;
        }

        const rendered = renderedLogsRef.current;

        if (logs.length === 0) {
            if (rendered.length > 0) {
                clear();
                renderedLogsRef.current = [];
            }

            queueMicrotask(() => setUnseenLines(0));

            return;
        }

        // Append the tail only when the on-screen lines are an exact prefix of
        // the new array. `logs` is also fed filtered subsets (flow-terminal), so
        // a length-only check reappends the tail over stale lines when it shrinks
        // then grows back.
        const isAppend = logs.length >= rendered.length && rendered.every((line, index) => line === logs[index]);

        if (isAppend) {
            const newLogs = logs.slice(rendered.length);

            if (newLogs.length > 0) {
                const batch = newLogs.filter(Boolean).map(processLog).join('\r\n');

                if (batch) {
                    write(batch + '\r\n');

                    if (isAtBottom) {
                        scrollToBottom();
                    } else {
                        queueMicrotask(() => setUnseenLines((count) => count + newLogs.length));
                    }
                }
            }
        } else {
            clear();

            const batch = logs.filter(Boolean).map(processLog).join('\r\n');

            if (batch) {
                write(batch + '\r\n');
            }

            scrollToBottom();
            queueMicrotask(() => setUnseenLines(0));
        }

        renderedLogsRef.current = logs;
    }, [logs, isReady, write, clear, scrollToBottom, isAtBottom]);

    const jumpToLatest = () => {
        scrollToBottom();
        setUnseenLines(0);
    };

    return (
        <div className={cn('relative min-h-0 overflow-hidden', className)}>
            <div
                className="absolute inset-0 touch-none overflow-hidden overscroll-contain"
                ref={containerRef}
                style={{ contain: 'strict' }}
            />
            {unseenLines > 0 && (
                <Button
                    aria-label="Jump to latest logs"
                    className="absolute right-3 bottom-3 z-10 shadow-md"
                    onClick={jumpToLatest}
                    size="sm"
                    type="button"
                    variant="secondary"
                >
                    <ArrowDown />
                    Jump to latest ({unseenLines})
                </Button>
            )}
        </div>
    );
}

export type { TerminalRef };
export default Terminal;
