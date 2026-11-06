package providers

import (
	"context"
	"strings"

	"pentagi/pkg/skills"

	"github.com/sirupsen/logrus"
)

// catalogueInputLimit keeps the flow request short enough to stay a focused
// similarity query instead of a whole brief.
const catalogueInputLimit = 800

// skillSwitch is the per-flow A/B switch exposed by the tools executor. The
// narrow interface keeps the catalogue gate testable without a full executor.
type skillSwitch interface {
	SkillsEnabled() bool
}

// skillCatalogueAllowed tells whether the flow may see the catalogue: the
// instance must enable it and the flow must not be the control arm of an A/B.
func skillCatalogueAllowed(enabled bool, ex skillSwitch) bool {
	if !enabled || ex == nil {
		return false
	}

	return ex.SkillsEnabled()
}

// skillCatalogueText renders the skill catalogue once per flow and then serves
// it from memory. Caching keeps every prompt of the flow identical (prompt
// cache, deterministic replay) and costs a single database round trip.
func (fp *flowProvider) skillCatalogueText(ctx context.Context) string {
	if fp == nil || fp.cfg == nil {
		return ""
	}
	if !skillCatalogueAllowed(fp.cfg.SkillCatalogueEnabled, fp.executor) {
		return ""
	}

	fp.skillCatalogueOnce.Do(func() {
		if fp.cfg.PgxPool == nil || fp.embedder == nil || !fp.embedder.IsAvailable() {
			return
		}

		store := skills.NewStore(fp.cfg.PgxPool, fp.embedder, fp.cfg.EmbeddingMaxTextBytes)
		packs := fp.skillPacks()
		catalogue, err := store.BuildCatalogue(ctx, fp.userID, skills.CatalogueOptions{
			Query:         fp.catalogueQuery(),
			Limit:         fp.cfg.SkillCatalogueLimit,
			IncludeDrafts: fp.cfg.SkillCatalogueIncludeDrafts,
			Packs:         packs,
		})
		if err != nil {
			logrus.WithContext(ctx).WithError(err).WithField("flow_id", fp.flowID).
				Warn("failed to build the skill catalogue, the prompts run without it")
			return
		}

		recordCatalogueEvent(ctx, store, fp.userID, fp.flowID, catalogue, packs)

		if catalogue.Text == "" {
			logrus.WithContext(ctx).WithField("flow_id", fp.flowID).
				Debug("no skill matches this flow, the prompts run without a catalogue")
			return
		}

		fp.skillCatalogue = catalogue.Text
		fp.skillCatalogueHash = catalogue.Hash
		logrus.WithContext(ctx).WithFields(logrus.Fields{
			"flow_id":   fp.flowID,
			"skills":    len(catalogue.Entries),
			"truncated": catalogue.Truncated,
			"hash":      catalogue.Hash,
			"chars":     len(catalogue.Text),
			"packs":     packs,
		}).Info("skill catalogue frozen for the flow")
	})

	return fp.skillCatalogue
}

// recordCatalogueEvent persists the slugs a flow was offered, so the benchmark
// can distinguish "shown but never read" from "read and used". It is best
// effort: a metrics failure must never remove the catalogue from the prompts.
func recordCatalogueEvent(ctx context.Context, store *skills.Store, userID, flowID int64,
	catalogue *skills.Catalogue, packs []string) {
	if store == nil || catalogue == nil {
		return
	}

	slugs := make([]string, 0, len(catalogue.Entries))
	for _, doc := range catalogue.Entries {
		slugs = append(slugs, doc.Slug)
	}

	event := skills.Event{
		Name:   skills.EventCatalogued,
		FlowID: &flowID,
		Details: map[string]any{
			"count":     len(slugs),
			"slugs":     slugs,
			"hash":      catalogue.Hash,
			"packs":     packs,
			"truncated": catalogue.Truncated,
		},
	}
	if err := store.RecordEvent(ctx, userID, event); err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("flow_id", flowID).
			Warn("failed to record the skill catalogue event")
	}
}

// skillPacks returns the pack selection stored on the flow, empty when the flow
// was created without a selection or when the executor is unavailable.
func (fp *flowProvider) skillPacks() []string {
	if fp == nil || fp.executor == nil {
		return nil
	}
	return fp.executor.SkillPacks()
}

// catalogueQuery combines the flow title with the head of the initial request,
// which is what the selection is ranked against.
func (fp *flowProvider) catalogueQuery() string {
	parts := make([]string, 0, 2)
	if title := strings.TrimSpace(fp.title); title != "" {
		parts = append(parts, title)
	}

	input := strings.TrimSpace(fp.flowInput)
	if input != "" {
		runes := []rune(input)
		if len(runes) > catalogueInputLimit {
			input = string(runes[:catalogueInputLimit])
		}
		parts = append(parts, input)
	}

	return strings.Join(parts, "\n")
}
