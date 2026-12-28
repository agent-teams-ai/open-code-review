// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func decodeDeclaration(raw any) ([]Requirement, error) {
	if raw == nil {
		return nil, fmt.Errorf("requirements is required: a list of {id, text, kind, source, basis, evidence_id, clause_of, ambiguity}")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("requirements is not encodable: %w", err)
	}
	var declared []Requirement
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&declared); err != nil {
		return nil, fmt.Errorf("requirements must be a list of {id, text, kind, source, basis, evidence_id, clause_of, ambiguity}: %w", err)
	}
	return declared, nil
}

// normalizeDerivedSource accepts the frozen vocabulary plus the wording the
// prompt uses, and refuses anything else.
func normalizeDerivedSource(source string) (string, error) {
	switch strings.TrimSpace(source) {
	case SourceOwnerStated:
		return SourceOwnerStated, nil
	case SourcePreservedContract:
		return SourcePreservedContract, nil
	case SourceImplied:
		return SourceImplied, nil
	case sourceNecessaryImplication:
		return SourceImplied, nil
	case "":
		return "", fmt.Errorf("source is required (owner_stated, preserved_contract or implied)")
	default:
		return "", fmt.Errorf("unknown source %q (owner_stated, preserved_contract or implied)", source)
	}
}

// bindProvenance attaches the evidence a derived obligation must carry. The rules
// are the point of the seam: an owner-stated obligation has to quote the owner,
// and a claim about existing behaviour has to cite a base-side observation that
// was actually seen in this run.
func (e *Executor) bindProvenance(ctx context.Context, req *Requirement, ownerText string) error {
	switch req.Source {
	case SourceOwnerStated:
		quote := strings.TrimSpace(req.Basis)
		if len([]rune(quote)) < minBasisQuote {
			return fmt.Errorf("owner_stated needs basis: the owner's words you rely on, quoted verbatim (at least %d characters)", minBasisQuote)
		}
		if ownerText == "" {
			return fmt.Errorf("owner_stated is impossible: this task carries no owner text")
		}
		if !containsQuote(ownerText, quote) {
			return fmt.Errorf("basis %q does not appear in the owner task; quote the owner's words, do not paraphrase them", quote)
		}
		req.Provenance = "owner text: \"" + quote + "\""
		return nil
	case SourcePreservedContract:
		obs, err := e.requireObservation(req.EvidenceID, true)
		if err != nil {
			return fmt.Errorf("preserved_contract %w", err)
		}
		if err := e.verifyCitation(ctx, obs); err != nil {
			return fmt.Errorf("preserved_contract %w", err)
		}
		// The commit and the bytes are named separately. Citing the content id as
		// a revision would point a reader at a blob while claiming a commit, so
		// the pinned commit is stated and the observed object is labelled as what
		// it is.
		req.Provenance = fmt.Sprintf("base commit %s at %s lines %d-%d, blob %s, observed as %s",
			obs.Commit, obs.Path, obs.StartLine, obs.EndLine, obs.Revision, obs.ID)
		return nil
	case SourceImplied:
		obs, err := e.requireObservation(req.EvidenceID, false)
		if err != nil {
			return fmt.Errorf("implied %w", err)
		}
		if err := e.verifyCitation(ctx, obs); err != nil {
			return fmt.Errorf("implied %w", err)
		}
		req.Provenance = fmt.Sprintf("necessary for the stated goal, grounded in %s at %s lines %d-%d of the %s commit %s",
			obs.ID, obs.Path, obs.StartLine, obs.EndLine, sideName(obs.Side), obs.Commit)
		return nil
	}
	return nil
}

// requireObservation resolves an evidence id. A preserved contract must come from
// the base side: claiming that head-side code is "existing behaviour" would let
// the candidate define the contract it is judged against.
func (e *Executor) requireObservation(id string, baseSide bool) (Observation, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Observation{}, fmt.Errorf("needs evidence_id: the observation that shows it")
	}
	obs, ok := e.obs.Get(trimmed)
	if !ok {
		return Observation{}, fmt.Errorf("cites %q, which is not an observation of this run", trimmed)
	}
	if baseSide && obs.Side != "old" {
		return Observation{}, fmt.Errorf("cites a %s-side observation (%s); existing behaviour has to be read from the base revision with side=old", obs.Side, obs.Path)
	}
	return obs, nil
}

// containsQuote reports whether the owner's words appear in the owner text after
// whitespace and case are normalised. Punctuation is kept: a quote that only
// matches by dropping punctuation is a paraphrase the owner did not write.
func containsQuote(ownerText, quote string) bool {
	return strings.Contains(normalizeProse(ownerText), normalizeProse(quote))
}

func normalizeProse(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// mergeDeclarations applies a declaration to the previous version. Existing ids
// keep their evidence history; new ids are appended in the declared order.
func mergeDeclarations(previous, declared []Requirement) []Requirement {
	byID := make(map[string]Requirement, len(previous)+len(declared))
	order := make([]string, 0, len(previous)+len(declared))
	for _, req := range previous {
		byID[req.ID] = req
		order = append(order, req.ID)
	}
	for _, req := range declared {
		if _, exists := byID[req.ID]; !exists {
			order = append(order, req.ID)
		}
		byID[req.ID] = req
	}
	sort.Strings(order)
	merged := make([]Requirement, 0, len(order))
	for _, id := range order {
		merged = append(merged, byID[id])
	}
	return merged
}

// intentDigest identifies one frozen interpretation, including the revision it
// replaces and the reason. Two declarations that differ only in why they changed
// are different versions of the intent.
func intentDigest(record IntentRecord, reqs []Requirement, revises, reason string) string {
	payload := struct {
		OwnerTextSHA256 string        `json:"owner_text_sha256"`
		Revises         string        `json:"revises,omitempty"`
		Reason          string        `json:"reason,omitempty"`
		Requirements    []Requirement `json:"requirements"`
	}{record.OwnerTextSHA256, revises, strings.TrimSpace(reason), reqs}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:])
}
