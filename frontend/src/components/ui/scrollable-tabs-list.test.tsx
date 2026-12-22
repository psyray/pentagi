import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Tabs, TabsTrigger } from '@/components/ui/tabs';

import { ScrollableTabsList } from './scrollable-tabs-list';

describe('ScrollableTabsList', () => {
    it('keeps the tab triggers inside a tablist', () => {
        render(
            <Tabs value="alpha">
                <ScrollableTabsList>
                    <TabsTrigger value="alpha">Alpha</TabsTrigger>
                    <TabsTrigger value="beta">Beta</TabsTrigger>
                </ScrollableTabsList>
            </Tabs>,
        );

        expect(screen.getByRole('tablist')).toBeInTheDocument();
        expect(screen.getByRole('tab', { name: 'Alpha' })).toBeInTheDocument();
        expect(screen.getByRole('tab', { name: 'Beta' })).toBeInTheDocument();
    });
});
