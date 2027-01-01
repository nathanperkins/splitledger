package ledger

import (
	"cmp"
	"slices"
	"strings"
)

// SuggestionRecord captures a single expense or recurring rule entry used to
// compute ranked payee and description autocomplete suggestions.
type SuggestionRecord struct {
	Payee       string
	Description string
	Date        string
}

// PayeeDescriptionSuggestions holds deduplicated, frequency-and-recency-ranked
// payee and description lists plus per-payee description pairings.
type PayeeDescriptionSuggestions struct {
	Payees            []string
	Descriptions      []string
	PayeeDescriptions map[string][]string
}

type textSuggestionStat struct {
	canonical  string
	lower      string
	count      int
	latestDate string
}

// cleanSuggestionText trims leading/trailing whitespace and collapses internal
// whitespace runs to a single space.
func cleanSuggestionText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func recordTextSuggestion(stats map[string]*textSuggestionStat, raw, date string) string {
	clean := cleanSuggestionText(raw)
	if clean == "" {
		return ""
	}
	key := strings.ToLower(clean)
	st, ok := stats[key]
	if !ok {
		stats[key] = &textSuggestionStat{
			canonical:  clean,
			lower:      key,
			count:      1,
			latestDate: date,
		}
		return key
	}
	st.count++
	if date > st.latestDate || (date == st.latestDate && clean < st.canonical) {
		st.latestDate = date
		st.canonical = clean
	}
	return key
}

func rankSuggestionStats(stats map[string]*textSuggestionStat, limit int) []string {
	if limit <= 0 || len(stats) == 0 {
		return []string{}
	}
	list := make([]*textSuggestionStat, 0, len(stats))
	for _, st := range stats {
		list = append(list, st)
	}
	slices.SortFunc(list, func(a, b *textSuggestionStat) int {
		if c := cmp.Compare(b.count, a.count); c != 0 {
			return c
		}
		if a.latestDate != b.latestDate {
			return strings.Compare(b.latestDate, a.latestDate)
		}
		return strings.Compare(a.lower, b.lower)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, len(list))
	for i, st := range list {
		out[i] = st.canonical
	}
	return out
}

// RankPayees deduplicates, normalizes whitespace, and ranks payees by
// frequency descending, latest date descending, then case-insensitive label ascending.
func RankPayees(records []SuggestionRecord, limit int) []string {
	if limit <= 0 || len(records) == 0 {
		return []string{}
	}
	payeeStats := make(map[string]*textSuggestionStat)
	for _, rec := range records {
		recordTextSuggestion(payeeStats, rec.Payee, rec.Date)
	}
	return rankSuggestionStats(payeeStats, limit)
}

// RankPayeeDescriptionSuggestions computes ranked payees, ranked global
// descriptions, and per-payee ranked descriptions (keyed by canonical payee
// for payees included in Payees).
func RankPayeeDescriptionSuggestions(records []SuggestionRecord, maxPayees, maxDescriptions, maxPerPayee int) PayeeDescriptionSuggestions {
	out := PayeeDescriptionSuggestions{
		Payees:            []string{},
		Descriptions:      []string{},
		PayeeDescriptions: map[string][]string{},
	}
	if len(records) == 0 {
		return out
	}

	payeeStats := make(map[string]*textSuggestionStat)
	descStats := make(map[string]*textSuggestionStat)
	byPayee := make(map[string]map[string]*textSuggestionStat)

	for _, rec := range records {
		payeeKey := recordTextSuggestion(payeeStats, rec.Payee, rec.Date)
		descKey := recordTextSuggestion(descStats, rec.Description, rec.Date)
		if payeeKey != "" && descKey != "" {
			inner := byPayee[payeeKey]
			if inner == nil {
				inner = make(map[string]*textSuggestionStat)
				byPayee[payeeKey] = inner
			}
			recordTextSuggestion(inner, rec.Description, rec.Date)
		}
	}

	out.Payees = rankSuggestionStats(payeeStats, maxPayees)
	out.Descriptions = rankSuggestionStats(descStats, maxDescriptions)

	if maxPerPayee > 0 {
		for _, canonicalPayee := range out.Payees {
			payeeKey := strings.ToLower(canonicalPayee)
			inner := byPayee[payeeKey]
			if len(inner) == 0 {
				continue
			}
			ranked := rankSuggestionStats(inner, maxPerPayee)
			if len(ranked) > 0 {
				out.PayeeDescriptions[canonicalPayee] = ranked
			}
		}
	}

	return out
}
