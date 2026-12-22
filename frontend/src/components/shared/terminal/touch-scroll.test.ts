import type { Terminal } from '@xterm/xterm';

import { describe, expect, it, vi } from 'vitest';

import { attachTerminalTouchScroll, isTerminalAtBottom } from './touch-scroll';

const touchEvent = (type: string, clientY?: number) => {
    const event = new Event(type, { bubbles: true, cancelable: true });

    Object.defineProperty(event, 'touches', {
        value: clientY === undefined ? [] : [{ clientY, identifier: 1 }],
    });

    return event;
};

const setup = () => {
    const container = document.createElement('div');

    Object.defineProperty(container, 'clientHeight', { configurable: true, value: 100 });

    const scrollLines = vi.fn();
    const terminal = {
        buffer: { active: { baseY: 10, viewportY: 10 } },
        rows: 10,
        scrollLines,
    } as unknown as Terminal;

    const detach = attachTerminalTouchScroll(container, terminal);

    return { container, detach, scrollLines, terminal };
};

describe('attachTerminalTouchScroll', () => {
    it('turns a vertical swipe into xterm scrollLines calls and consumes the gesture', () => {
        const { container, scrollLines } = setup();

        container.dispatchEvent(touchEvent('touchstart', 100));

        const move = touchEvent('touchmove', 60);
        container.dispatchEvent(move);

        // 40 px over a 10 px row is 4 lines, scrolled up (negative swipe delta).
        expect(scrollLines).toHaveBeenCalledWith(4);
        expect(move.defaultPrevented).toBe(true);

        container.dispatchEvent(touchEvent('touchend'));
    });

    it('leaves a small tap to xterm', () => {
        const { container, scrollLines } = setup();

        container.dispatchEvent(touchEvent('touchstart', 100));

        const move = touchEvent('touchmove', 98);
        container.dispatchEvent(move);

        expect(scrollLines).not.toHaveBeenCalled();
        expect(move.defaultPrevented).toBe(false);

        container.dispatchEvent(touchEvent('touchend'));
    });

    it('detaches every listener', () => {
        const { container, detach, scrollLines } = setup();

        detach();
        container.dispatchEvent(touchEvent('touchstart', 100));
        container.dispatchEvent(touchEvent('touchmove', 40));

        expect(scrollLines).not.toHaveBeenCalled();
    });

    it('reports whether the viewport is at the bottom', () => {
        const { terminal } = setup();

        expect(isTerminalAtBottom(terminal)).toBe(true);

        Object.defineProperty(terminal.buffer.active, 'viewportY', { configurable: true, value: 2 });

        expect(isTerminalAtBottom(terminal)).toBe(false);
    });
});
