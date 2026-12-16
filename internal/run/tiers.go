package run

import (
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// tiered is what the claim copies onto a run's record of where its ticket
// stands among the tiers, never rewritten after:
// the ticket's level, its entry's tier, whether it was taken below that
// tier, and its tags, the ticket's where it has some, else its Builder
// table's, each as its word.
type tiered struct {
	level, tier int
	below       bool
	tags        []string
}

// tieredAt finds the ticket's place by the charter's one lookup (Place) and
// judges it by preflight's rule (ticket.TierRule), which preflight passed on
// the same commit: it is taken below its tier where a person allowed it, or
// where no Builder of its repository that takes tasks reaches its level, one
// kept for shadowing not counted. A read maps the ticket's tags through the
// current aliases.
func tieredAt(ch *charter.Charter, t *ticket.Ticket) (tiered, error) {
	p, err := ch.Place(t.To, t.Model, t.Effort)
	if err != nil {
		return tiered{}, err
	}
	below, _, err := ticket.TierRule(t, p)
	if err != nil {
		return tiered{}, err
	}
	tags := p.Tags
	if len(t.Tags) > 0 {
		if tags, err = ch.Tags.Canonical(t.Tags); err != nil {
			return tiered{}, err
		}
	}
	return tiered{level: t.Level, tier: p.Entry.Tier, below: below, tags: tags}, nil
}

// onto writes the four onto a record.
func (c tiered) onto(rec *ticket.RunRecord) {
	rec.Level, rec.Tier, rec.BelowTier, rec.Tags = c.level, c.tier, c.below, c.tags
}

// tieredOf is a record's four, which a gate judged again copies from the run
// whose session made its commit.
func tieredOf(rec *ticket.RunRecord) tiered {
	return tiered{level: rec.Level, tier: rec.Tier, below: rec.BelowTier, tags: rec.Tags}
}
