import type { Terminal } from '@xterm/xterm';

const DRAG_THRESHOLD_PX = 4;

/**
 * xterm 6 renders its own synthetic scrollable element, driven by wheel events
 * and with no touch handler. On mobile a vertical swipe therefore never moves
 * the history, and because the gesture is not consumed it chains to the page
 * (pull-to-refresh). Translate the swipe into scrollLines() and prevent the
 * browser from handling it. Taps below the threshold are left to xterm so its
 * own pointer handling (selection, links) keeps working.
 */
export function attachTerminalTouchScroll(container: HTMLElement, terminal: Terminal): () => void {
    let activeTouchId: null | number = null;
    let dragging = false;
    let lastY = 0;
    let remainder = 0;
    let startY = 0;

    const lineHeight = () => {
        const height = container.clientHeight;
        const rows = terminal.rows;

        return height > 0 && rows > 0 ? height / rows : 16;
    };

    const onTouchStart = (event: TouchEvent) => {
        if (event.touches.length !== 1) {
            activeTouchId = null;
            dragging = false;

            return;
        }

        const touch = event.touches[0];

        if (!touch) {
            return;
        }

        activeTouchId = touch.identifier;
        startY = touch.clientY;
        lastY = touch.clientY;
        remainder = 0;
        dragging = false;
    };

    const onTouchMove = (event: TouchEvent) => {
        if (activeTouchId === null) {
            return;
        }

        let touch: Touch | undefined;

        for (let index = 0; index < event.touches.length; index++) {
            const candidate = event.touches[index];

            if (candidate?.identifier === activeTouchId) {
                touch = candidate;

                break;
            }
        }

        if (!touch) {
            return;
        }

        const currentY = touch.clientY;
        const deltaY = currentY - lastY;
        lastY = currentY;

        if (!dragging) {
            if (Math.abs(currentY - startY) < DRAG_THRESHOLD_PX) {
                return;
            }

            dragging = true;
        }

        event.preventDefault();
        remainder += deltaY;

        const lines = Math.trunc(remainder / lineHeight());

        if (lines !== 0) {
            // Dragging down reveals earlier lines, which scrollLines expresses as
            // a negative amount.
            terminal.scrollLines(-lines);
            remainder -= lines * lineHeight();
        }
    };

    const endTouch = () => {
        activeTouchId = null;
        dragging = false;
        remainder = 0;
    };

    container.addEventListener('touchstart', onTouchStart, { passive: true });
    container.addEventListener('touchmove', onTouchMove, { passive: false });
    container.addEventListener('touchend', endTouch, { passive: true });
    container.addEventListener('touchcancel', endTouch, { passive: true });

    return () => {
        container.removeEventListener('touchstart', onTouchStart);
        container.removeEventListener('touchmove', onTouchMove);
        container.removeEventListener('touchend', endTouch);
        container.removeEventListener('touchcancel', endTouch);
    };
}

export function isTerminalAtBottom(terminal: Terminal): boolean {
    return terminal.buffer.active.viewportY >= terminal.buffer.active.baseY;
}
