// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package requirementstask

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// FindingSchemaVersion identifies the durable finding record.
const FindingSchemaVersion = "ocr.requirements-finding/v1"

var (
	// ErrDuplicateFinding is returned when the same finding identity is stored
	// twice. Identity is derived from the submission, so a retry that re-derives
	// the same identity is a duplicate rather than a second fact.
	ErrDuplicateFinding = errors.New("requirements: duplicate finding")
	// ErrStaleCandidate means the finding was produced against another candidate.
	ErrStaleCandidate = errors.New("requirements: finding belongs to a different candidate")
	// ErrStaleSource means the source revision the finding cites is no longer the
	// candidate's revision for that path.
	ErrStaleSource = errors.New("requirements: cited source revision is stale")
	// ErrInvalidEvidence means the cited observation does not exist or does not
	// cover the cited range.
	ErrInvalidEvidence = errors.New("requirements: cited evidence is not an observation of this run")
	// ErrUnknownRequirement means the finding names a requirement the run does not
	// track.
	ErrUnknownRequirement = errors.New("requirements: unknown requirement")
	// ErrMissingClaimKind means a current submission did not say whether it is
	// claiming satisfaction or a violation. Defaulting it to satisfaction would
	// turn an unlabelled note into a verdict, so it is refused instead.
	ErrMissingClaimKind = errors.New("requirements: claim_kind is required (satisfaction or violation)")
	// ErrOptionalViolation means a violation was claimed for an optional item,
	// which is advice and not an obligation.
	ErrOptionalViolation = errors.New("requirements: an optional improvement cannot be violated")
	// ErrAmbiguousViolation means a violation was claimed for a requirement whose
	// interpretation the owner left open. The honest result is ambiguity, not a
	// verdict on one reading.
	ErrAmbiguousViolation = errors.New("requirements: an ambiguous requirement cannot be confirmed violated")
)

// Finding is one accepted, durably stored conclusion about one requirement.
type Finding struct {
	SchemaVersion string `json:"schema_version"`
	ID            string `json:"id"`
	CandidateID   string `json:"candidate_id"`
	// RunID is the investigation this finding belongs to. A store directory can
	// be reused by several runs (the CLI keeps one artifact directory), so a
	// finding without this run's id is another run's evidence and is never
	// imported into this result. A v1 record has no run id and is therefore
	// history, not a current finding.
	RunID         string `json:"run_id,omitempty"`
	RequirementID string `json:"requirement_id"`
	Path          string `json:"path"`
	// Side is the revision side the cited evidence was read from: new (head) or
	// old (base). A base-side finding is legitimate evidence about the change,
	// but it must never be re-read as head-side applicability.
	Side string `json:"side"`
	// Commit is the pinned candidate commit the evidence was read from, and
	// Revision is the content object at Path within that commit. Keeping both
	// means a stored finding names its revision and its bytes separately, so a
	// content id can never be read back as the revision it came from.
	Commit        string `json:"commit,omitempty"`
	Revision      string `json:"revision"`
	ObservationID string `json:"observation_id"`
	EvidenceSHA   string `json:"evidence_sha256"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Claim         string `json:"claim"`
	// ClaimKind is satisfaction or violation. Keeping it explicit is what lets a
	// result say "this clause is violated" rather than "this clause has a note".
	ClaimKind  string `json:"claim_kind"`
	RecordedAt string `json:"recorded_at"`
}

// FindingDraft is the unvalidated submission shape. A model produces this; only
// Validate turns it into a Finding, so arbitrary model JSON never becomes a fact.
type FindingDraft struct {
	RequirementID string
	Path          string
	Revision      string
	ObservationID string
	StartLine     int
	EndLine       int
	Claim         string
	ClaimKind     string
}

// Validate binds a draft to the run's candidate, inventory and observations. It
// fails closed: an ambiguous or mismatched identity is rejected rather than
// coerced into the nearest plausible value.
func Validate(draft FindingDraft, ident Identity, inv *Inventory, obs *ObservationLog, reqs map[string]Requirement, runID string) (Finding, error) {
	spec, ok := reqs[draft.RequirementID]
	if !ok {
		return Finding{}, fmt.Errorf("%w: %q", ErrUnknownRequirement, draft.RequirementID)
	}
	kind := draft.ClaimKind
	if strings.TrimSpace(kind) == "" {
		// Current submissions must state the claim kind. Historical v1 records
		// are decoded as satisfactions in FindingStore.read, which is the only
		// place legacy compatibility is allowed to apply.
		return Finding{}, ErrMissingClaimKind
	}
	switch kind {
	case ClaimSatisfaction:
	case ClaimViolation:
		if spec.Kind == KindOptional {
			return Finding{}, fmt.Errorf("%w: %s is optional", ErrOptionalViolation, draft.RequirementID)
		}
		if spec.Ambiguous != "" {
			return Finding{}, fmt.Errorf("%w: %s is ambiguous", ErrAmbiguousViolation, draft.RequirementID)
		}
	default:
		return Finding{}, fmt.Errorf("requirements: unknown claim kind %q", draft.ClaimKind)
	}
	if strings.TrimSpace(draft.Claim) == "" {
		return Finding{}, fmt.Errorf("requirements: claim is empty")
	}
	status, ok := inv.Allows(draft.Path)
	if !ok {
		return Finding{}, fmt.Errorf("requirements: evidence path not authorized (%s)", status)
	}
	norm, err := normalizePath(draft.Path)
	if err != nil {
		return Finding{}, err
	}
	observation, ok := obs.Get(draft.ObservationID)
	if !ok {
		return Finding{}, fmt.Errorf("%w: unknown observation %q", ErrInvalidEvidence, draft.ObservationID)
	}
	if observation.Path != norm {
		return Finding{}, fmt.Errorf("%w: observation is for %q, finding cites %q", ErrInvalidEvidence, observation.Path, norm)
	}
	if draft.Revision != "" && draft.Revision != observation.Revision {
		return Finding{}, fmt.Errorf("%w: finding cites %s, observation is at %s", ErrStaleSource, draft.Revision, observation.Revision)
	}
	if draft.StartLine < observation.StartLine || draft.EndLine > observation.EndLine || draft.StartLine > draft.EndLine || draft.StartLine < 1 {
		return Finding{}, fmt.Errorf("%w: cited range %d-%d is outside observed range %d-%d",
			ErrInvalidEvidence, draft.StartLine, draft.EndLine, observation.StartLine, observation.EndLine)
	}

	if observation.Side == "old" && ident.Base == "" {
		return Finding{}, fmt.Errorf("%w: base-side evidence cited but the candidate has no base", ErrStaleSource)
	}
	// The observation must name the pinned commit for its own side. A finding is
	// evidence about one revision; an observation that cannot say which revision
	// it came from is not bindable, and one bound to another commit would launder
	// that commit's bytes into this candidate's result.
	if err := verifyPinnedCommit(ident, observation.Side, observation.Commit); err != nil {
		return Finding{}, fmt.Errorf("%w: %v", ErrStaleSource, err)
	}

	id := findingID(runID, ident.Digest, draft.RequirementID, norm, observation, kind)
	return Finding{
		SchemaVersion: FindingSchemaVersion, ID: id, CandidateID: ident.Digest, RunID: runID,
		RequirementID: draft.RequirementID, Path: norm, Side: observation.Side,
		Commit: observation.Commit, Revision: observation.Revision,
		ObservationID: observation.ID, EvidenceSHA: observation.ContentSHA,
		StartLine: draft.StartLine, EndLine: draft.EndLine, Claim: strings.TrimSpace(draft.Claim),
		ClaimKind: kind, RecordedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

// findingID is derived from the candidate, the requirement, the path and the
// observed evidence — not from the claim text, so a reworded duplicate of the
// same evidence is still the same finding identity.
func findingID(runID, candidateID, requirementID, path string, obs Observation, claimKind string) string {
	return "find-" + shortHash(runID, candidateID, requirementID, path, obs.Side, obs.Revision, obs.ContentSHA, claimKind)
}

// CheckFresh verifies a stored finding against the current repository state. This
// is what stops an accepted result from being reused after the source moved: the
// path still exists, but its object id no longer matches the cited revision.
func CheckFresh(f Finding, ident Identity, current map[string]string) error {
	return CheckApplicable(f, ident, current, nil)
}

// CheckApplicable verifies a finding against the revision map for the side it
// claims. Head-side findings are checked against head only; a base-side finding
// needs the base map and is rejected without it, so base evidence cannot be
// silently rebound to head by passing the head tree.
func CheckApplicable(f Finding, ident Identity, head, base map[string]string) error {
	if f.CandidateID != ident.Digest {
		return fmt.Errorf("%w: finding cites %s, candidate is %s", ErrStaleCandidate, f.CandidateID, ident.Digest)
	}
	current := head
	where := "the current head"
	switch f.Side {
	case "", "new":
	case "old":
		if base == nil {
			return fmt.Errorf("%w: base-side finding for %q cannot be checked without the base revision", ErrStaleSource, f.Path)
		}
		current, where = base, "the candidate base"
	default:
		return fmt.Errorf("%w: unknown evidence side %q", ErrStaleSource, f.Side)
	}
	sha, ok := current[f.Path]
	if !ok {
		return fmt.Errorf("%w: %q is not tracked at %s", ErrStaleSource, f.Path, where)
	}
	if sha != f.Revision {
		return fmt.Errorf("%w: %q is %s at %s, finding cites %s", ErrStaleSource, f.Path, sha, where, f.Revision)
	}
	// A record written before the commit was stored has no revision identity to
	// check and is history, not current evidence. Anything newer must name the
	// pinned commit for its side.
	if f.Commit != "" {
		if err := verifyPinnedCommit(ident, f.Side, f.Commit); err != nil {
			return fmt.Errorf("%w: %v", ErrStaleSource, err)
		}
	}
	return nil
}

// FindingStore is the smallest durable local mechanism the existing architecture
// supports: one JSON file per finding, written atomically, no database and no
// queue. A directory the caller already treats as an artifact location is enough.
type FindingStore struct {
	dir string
	mu  sync.Mutex
}

// NewFindingStore creates the store directory.
func NewFindingStore(dir string) (*FindingStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("requirements: create finding store: %w", err)
	}
	return &FindingStore{dir: dir}, nil
}

// Dir exposes the store location for evidence collection.
func (s *FindingStore) Dir() string { return s.dir }

func (s *FindingStore) path(id string) string { return filepath.Join(s.dir, id+".json") }

// Put writes a finding durably and refuses to replace an existing one. The write
// goes to a temporary file that is fsynced before the rename, so the finding is
// complete on disk at the moment its final name exists — which is what makes the
// ordering claim (stored before the next request) checkable from another process.
func (s *FindingStore) Put(f Finding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	final := s.path(f.ID)
	if _, err := os.Stat(final); err == nil {
		return fmt.Errorf("%w: %s", ErrDuplicateFinding, f.ID)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("requirements: inspect finding %s: %w", f.ID, err)
	}

	payload, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("requirements: encode finding: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".finding-*.tmp")
	if err != nil {
		return fmt.Errorf("requirements: create finding temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		return fmt.Errorf("requirements: write finding: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("requirements: sync finding: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("requirements: close finding: %w", err)
	}
	if err := os.Rename(tmpName, final); err != nil {
		return fmt.Errorf("requirements: publish finding: %w", err)
	}
	syncDir(s.dir)
	return nil
}

// List returns every stored finding in id order. An unparseable record is an
// error, not a skipped file: a half-written finding must never be silently
// dropped from the accepted set.
func (s *FindingStore) List() ([]Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("requirements: read finding store: %w", err)
	}
	var out []Finding
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		rec, err := s.read(filepath.Join(s.dir, name))
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Get returns one stored finding.
func (s *FindingStore) Get(id string) (Finding, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.read(s.path(id))
	if err != nil {
		return Finding{}, false
	}
	return rec, true
}

// Count returns the number of stored findings.
func (s *FindingStore) Count() int {
	list, err := s.List()
	if err != nil {
		return -1
	}
	return len(list)
}

func (s *FindingStore) read(path string) (Finding, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Finding{}, fmt.Errorf("requirements: read finding %s: %w", filepath.Base(path), err)
	}
	var f Finding
	if err := json.Unmarshal(raw, &f); err != nil {
		return Finding{}, fmt.Errorf("requirements: corrupt finding %s: %w", filepath.Base(path), err)
	}
	// Legacy decode, restricted to records read back from disk: a v1 finding
	// predates claim kinds and meant a resolution, and one that predates run ids
	// belongs to no current run (RunID stays empty).
	if f.ClaimKind == "" {
		f.ClaimKind = ClaimSatisfaction
	}
	return f, nil
}

// ListRun returns only the findings that belong to runID. Records from another
// run, and legacy records with no run id, stay on disk untouched but are not
// part of this result: reusing an artifact directory must not import a previous
// investigation's conclusions.
func (s *FindingStore) ListRun(runID string) ([]Finding, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	if runID == "" {
		return nil, fmt.Errorf("requirements: run id is empty")
	}
	out := make([]Finding, 0, len(all))
	for _, finding := range all {
		if finding.RunID == runID {
			out = append(out, finding)
		}
	}
	return out, nil
}
