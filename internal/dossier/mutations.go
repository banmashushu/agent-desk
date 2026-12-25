package dossier

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"agent-desk/internal/config"
	"agent-desk/internal/todos"
)

// ErrHumanLocked is returned when an agent attempts to overwrite or remove a
// human-verified fact or human decision.
var ErrHumanLocked = errors.New("dossier: cannot overwrite human-verified fact or decision")

// RecordFactRequest adds a confirmed fact or unverified hypothesis to a dossier.
type RecordFactRequest struct {
	Statement       string
	Confirmed       bool
	EvidenceRefs    []string
	ProducedByStep  string
	VerifiedByHuman bool
}

// AddSource adds or updates an external SourceRef on dossierID (deduplicated by
// normalized URI when present).
func (s *Store) AddSource(dossierID string, src SourceRef) (SourceRef, error) {
	if s == nil {
		return src, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return SourceRef{}, err
	}
	src.URI = strings.TrimSpace(src.URI)
	src.Title = strings.TrimSpace(src.Title)
	src.Summary = strings.TrimSpace(src.Summary)
	if src.URI == "" && src.Summary == "" && src.Title == "" {
		return SourceRef{}, errors.New("dossier: source requires uri, title, or summary")
	}
	if src.Platform == "" {
		src.Platform = InferSourcePlatform(src.URI)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return SourceRef{}, err
	}
	if !ok {
		return SourceRef{}, fmt.Errorf("dossier: %s not found", dossierID)
	}

	now := s.nowTime()
	if src.FetchedAt.IsZero() {
		src.FetchedAt = now
	}
	// Deduplicate by exact URI, explicit ID, or matching (Platform, ChannelID, MessageTS).
	src.ChannelID = strings.TrimSpace(src.ChannelID)
	src.MessageTS = strings.TrimSpace(src.MessageTS)
	src.ThreadTS = strings.TrimSpace(src.ThreadTS)
	for i := range d.Sources {
		sameID := src.ID != "" && d.Sources[i].ID == src.ID
		sameURI := src.URI != "" && strings.EqualFold(strings.TrimSpace(d.Sources[i].URI), src.URI)
		sameMsgTS := src.MessageTS != "" && d.Sources[i].MessageTS == src.MessageTS &&
			d.Sources[i].Platform == src.Platform &&
			(src.ChannelID == "" || d.Sources[i].ChannelID == "" || strings.EqualFold(d.Sources[i].ChannelID, src.ChannelID))
		if sameID || sameURI || sameMsgTS {
			if src.Title != "" {
				d.Sources[i].Title = src.Title
			}
			if src.Summary != "" {
				d.Sources[i].Summary = src.Summary
			}
			if src.Author != "" {
				d.Sources[i].Author = src.Author
			}
			if src.ChannelID != "" {
				d.Sources[i].ChannelID = src.ChannelID
			}
			if src.Channel != "" {
				d.Sources[i].Channel = src.Channel
			}
			if src.MessageTS != "" {
				d.Sources[i].MessageTS = src.MessageTS
			}
			if src.ThreadTS != "" {
				d.Sources[i].ThreadTS = src.ThreadTS
			}
			if src.URI != "" && d.Sources[i].URI == "" {
				d.Sources[i].URI = src.URI
			}
			if src.RawArtifactPath != "" {
				d.Sources[i].RawArtifactPath = src.RawArtifactPath
			}
			if src.Platform != "" {
				d.Sources[i].Platform = src.Platform
			}
			if src.Hydrated {
				d.Sources[i].Hydrated = true
			}
			d.Sources[i].FetchedAt = src.FetchedAt
			d.Sources[i].Stale = false
			if err := s.saveLocked(&d); err != nil {
				return SourceRef{}, err
			}
			return d.Sources[i], nil
		}
	}

	if src.ID == "" {
		src.ID = newID("src")
	}
	if src.Title == "" {
		src.Title = src.URI
	}
	d.Sources = append(d.Sources, src)
	if err := s.saveLocked(&d); err != nil {
		return SourceRef{}, err
	}
	return src, nil
}

// RemoveSource removes a SourceRef by ID.
func (s *Store) RemoveSource(dossierID, sourceID string) error {
	if s == nil {
		return errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("dossier: %s not found", dossierID)
	}
	before := len(d.Sources)
	d.Sources = slices.DeleteFunc(d.Sources, func(sr SourceRef) bool { return sr.ID == sourceID })
	if len(d.Sources) == before {
		return nil
	}
	return s.saveLocked(&d)
}

// RecordFact appends a ConfirmedFact or Hypothesis to dossierID, preserving
// any human-verified facts untouched.
func (s *Store) RecordFact(dossierID string, req RecordFactRequest) (FactItem, error) {
	if s == nil {
		return FactItem{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return FactItem{}, err
	}
	stmt := strings.TrimSpace(req.Statement)
	if stmt == "" {
		return FactItem{}, errors.New("dossier: fact statement is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return FactItem{}, err
	}
	if !ok {
		return FactItem{}, fmt.Errorf("dossier: %s not found", dossierID)
	}

	now := s.nowTime()
	item := FactItem{
		ID:              newID("fact"),
		Statement:       stmt,
		EvidenceRefs:    cleanStrings(req.EvidenceRefs),
		ProducedByStep:  strings.TrimSpace(req.ProducedByStep),
		VerifiedByHuman: req.VerifiedByHuman,
		UpdatedAt:       now,
	}

	if req.Confirmed {
		for i, existing := range d.Facts.ConfirmedFacts {
			if strings.EqualFold(strings.TrimSpace(existing.Statement), stmt) {
				if existing.VerifiedByHuman && !req.VerifiedByHuman {
					return existing, nil
				}
				merged := existing
				merged.EvidenceRefs = mergeUniqueStrings(existing.EvidenceRefs, item.EvidenceRefs)
				merged.VerifiedByHuman = existing.VerifiedByHuman || req.VerifiedByHuman
				merged.UpdatedAt = now
				d.Facts.ConfirmedFacts[i] = merged
				if err := s.saveLocked(&d); err != nil {
					return FactItem{}, err
				}
				return merged, nil
			}
		}
		// Remove matching unverified hypothesis if now confirmed.
		d.Facts.Hypotheses = slices.DeleteFunc(d.Facts.Hypotheses, func(h FactItem) bool {
			return strings.EqualFold(strings.TrimSpace(h.Statement), stmt)
		})
		d.Facts.ConfirmedFacts = append(d.Facts.ConfirmedFacts, item)
	} else {
		// Do not downgrade an already human-verified confirmed fact back to a hypothesis.
		for _, existing := range d.Facts.ConfirmedFacts {
			if strings.EqualFold(strings.TrimSpace(existing.Statement), stmt) {
				if existing.VerifiedByHuman && !req.VerifiedByHuman {
					return FactItem{}, ErrHumanLocked
				}
				return existing, nil
			}
		}
		for i, existing := range d.Facts.Hypotheses {
			if strings.EqualFold(strings.TrimSpace(existing.Statement), stmt) {
				existing.EvidenceRefs = mergeUniqueStrings(existing.EvidenceRefs, item.EvidenceRefs)
				existing.UpdatedAt = now
				d.Facts.Hypotheses[i] = existing
				if err := s.saveLocked(&d); err != nil {
					return FactItem{}, err
				}
				return existing, nil
			}
		}
		d.Facts.Hypotheses = append(d.Facts.Hypotheses, item)
	}

	if err := s.saveLocked(&d); err != nil {
		return FactItem{}, err
	}
	return item, nil
}

// PromoteHypothesis promotes an unverified hypothesis to a human-verified confirmed fact.
func (s *Store) PromoteHypothesis(dossierID, hypothesisID string) (FactItem, error) {
	if s == nil {
		return FactItem{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return FactItem{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return FactItem{}, err
	}
	if !ok {
		return FactItem{}, fmt.Errorf("dossier: %s not found", dossierID)
	}
	idx := slices.IndexFunc(d.Facts.Hypotheses, func(h FactItem) bool { return h.ID == hypothesisID })
	if idx < 0 {
		return FactItem{}, fmt.Errorf("dossier: hypothesis %q not found", hypothesisID)
	}
	promoted := d.Facts.Hypotheses[idx]
	promoted.VerifiedByHuman = true
	promoted.UpdatedAt = s.nowTime()
	d.Facts.Hypotheses = slices.Delete(d.Facts.Hypotheses, idx, idx+1)
	d.Facts.ConfirmedFacts = append(d.Facts.ConfirmedFacts, promoted)
	if err := s.saveLocked(&d); err != nil {
		return FactItem{}, err
	}
	return promoted, nil
}

// DismissHypothesis removes an unverified hypothesis from dossierID.
func (s *Store) DismissHypothesis(dossierID, hypothesisID string) error {
	if s == nil {
		return errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("dossier: %s not found", dossierID)
	}
	before := len(d.Facts.Hypotheses)
	d.Facts.Hypotheses = slices.DeleteFunc(d.Facts.Hypotheses, func(h FactItem) bool { return h.ID == hypothesisID })
	if len(d.Facts.Hypotheses) == before {
		return nil
	}
	return s.saveLocked(&d)
}

// AddDecision appends or updates a DecisionRecord. An agent cannot overwrite
// an existing human decision on the same topic.
func (s *Store) AddDecision(dossierID string, dec DecisionRecord) (DecisionRecord, error) {
	if s == nil {
		return DecisionRecord{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return DecisionRecord{}, err
	}
	dec.Topic = strings.TrimSpace(dec.Topic)
	dec.Decision = strings.TrimSpace(dec.Decision)
	dec.Rationale = strings.TrimSpace(dec.Rationale)
	dec.DecidedBy = strings.TrimSpace(dec.DecidedBy)
	if dec.Decision == "" {
		return DecisionRecord{}, errors.New("dossier: decision text is required")
	}
	if dec.Topic == "" {
		dec.Topic = "General"
	}
	if dec.DecidedBy == "" {
		dec.DecidedBy = "human"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return DecisionRecord{}, err
	}
	if !ok {
		return DecisionRecord{}, fmt.Errorf("dossier: %s not found", dossierID)
	}
	now := s.nowTime()
	if dec.At.IsZero() {
		dec.At = now
	}
	for i, existing := range d.Facts.Decisions {
		if strings.EqualFold(strings.TrimSpace(existing.Topic), dec.Topic) {
			if existing.DecidedBy == "human" && dec.DecidedBy != "human" {
				return DecisionRecord{}, ErrHumanLocked
			}
			dec.ID = existing.ID
			d.Facts.Decisions[i] = dec
			if err := s.saveLocked(&d); err != nil {
				return DecisionRecord{}, err
			}
			return dec, nil
		}
	}
	if dec.ID == "" {
		dec.ID = newID("dec")
	}
	d.Facts.Decisions = append(d.Facts.Decisions, dec)
	if err := s.saveLocked(&d); err != nil {
		return DecisionRecord{}, err
	}
	return dec, nil
}

// ProposeMemory queues a MemoryCandidate for human approval before promotion
// into config.MemoryStore.
func (s *Store) ProposeMemory(dossierID string, cand MemoryCandidate) (MemoryCandidate, error) {
	if s == nil {
		return MemoryCandidate{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return MemoryCandidate{}, err
	}
	cand.Title = strings.TrimSpace(cand.Title)
	cand.Content = strings.TrimSpace(cand.Content)
	if cand.Title == "" || cand.Content == "" {
		return MemoryCandidate{}, errors.New("dossier: memory candidate requires title and content")
	}
	if norm, ok := config.NormalizeMemoryCategory(string(cand.Category)); ok {
		cand.Category = norm
	} else {
		cand.Category = config.MemoryCategoryPitfall
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return MemoryCandidate{}, err
	}
	if !ok {
		return MemoryCandidate{}, fmt.Errorf("dossier: %s not found", dossierID)
	}
	for i, existing := range d.MemoryCandidates {
		if strings.EqualFold(strings.TrimSpace(existing.Title), cand.Title) {
			d.MemoryCandidates[i].Category = cand.Category
			d.MemoryCandidates[i].Content = cand.Content
			if err := s.saveLocked(&d); err != nil {
				return MemoryCandidate{}, err
			}
			return d.MemoryCandidates[i], nil
		}
	}
	if cand.ID == "" {
		cand.ID = newID("mem")
	}
	d.MemoryCandidates = append(d.MemoryCandidates, cand)
	if err := s.saveLocked(&d); err != nil {
		return MemoryCandidate{}, err
	}
	return cand, nil
}

// MarkMemoryAccepted marks a MemoryCandidate as accepted after promotion into
// the shared project memory store.
func (s *Store) MarkMemoryAccepted(dossierID, candidateID string) (MemoryCandidate, error) {
	if s == nil {
		return MemoryCandidate{}, errors.New("dossier: store is nil")
	}
	if err := validateID(dossierID); err != nil {
		return MemoryCandidate{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok, err := s.getLocked(dossierID)
	if err != nil {
		return MemoryCandidate{}, err
	}
	if !ok {
		return MemoryCandidate{}, fmt.Errorf("dossier: %s not found", dossierID)
	}
	for i := range d.MemoryCandidates {
		if d.MemoryCandidates[i].ID == candidateID {
			d.MemoryCandidates[i].Accepted = true
			if err := s.saveLocked(&d); err != nil {
				return MemoryCandidate{}, err
			}
			return d.MemoryCandidates[i], nil
		}
	}
	return MemoryCandidate{}, fmt.Errorf("dossier: memory candidate %q not found", candidateID)
}

// HasArtifactFromStep reports whether stepID has already written an artifact of
// kind (or any kind when kind == "") on dossierID.
func (s *Store) HasArtifactFromStep(dossierID, stepID string, kind ArtifactKind) bool {
	if s == nil || strings.TrimSpace(dossierID) == "" || strings.TrimSpace(stepID) == "" {
		return false
	}
	d, ok, err := s.Get(dossierID)
	if err != nil || !ok {
		return false
	}
	for _, a := range d.Artifacts {
		if a.ProducedByStep == stepID && (kind == "" || a.Kind == kind) {
			return true
		}
	}
	return false
}

// InferSourcePlatform inspects a URL and classifies its source platform.
func InferSourcePlatform(rawURL string) todos.Platform {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return todos.PlatformLink
	}
	host := strings.ToLower(u.Host)
	path := strings.ToLower(u.Path)
	switch {
	case strings.Contains(host, "atlassian.net") && strings.Contains(path, "/wiki"):
		return todos.PlatformConfluence
	case strings.Contains(host, "confluence"):
		return todos.PlatformConfluence
	case strings.Contains(host, "atlassian.net") || strings.Contains(host, "jira"):
		return todos.PlatformJira
	case strings.Contains(host, "slack.com"):
		return todos.PlatformSlack
	case strings.Contains(host, "github.com"):
		return todos.PlatformGitHub
	case strings.Contains(host, "linear.app"):
		return todos.PlatformLinear
	case strings.Contains(host, "notion.so") || strings.Contains(host, "notion.site"):
		return todos.PlatformNotion
	case strings.Contains(host, "feishu.cn") || strings.Contains(host, "larksuite.com"):
		return todos.PlatformFeishu
	case strings.Contains(host, "dingtalk.com"):
		return todos.PlatformDingTalk
	case strings.Contains(host, "weixin.qq.com") || strings.Contains(host, "work.weixin"):
		return todos.PlatformWeCom
	default:
		return todos.PlatformLink
	}
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func mergeUniqueStrings(a, b []string) []string {
	out := cleanStrings(a)
	for _, s := range b {
		if t := strings.TrimSpace(s); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}
