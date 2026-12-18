// Package jobdependencies normalizes explicit repository-scoped dependency
// declarations and authenticated observations for a read-only Jobs preview.
// It does not read files, query GitHub, persist state, or authorize execution.
package jobdependencies

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxDeclarationBytes = 64 << 10
	maxNodes            = 250
	maxEdges            = 1000
	maxObservationAge   = 30 * time.Second
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
var sha = regexp.MustCompile(`^[a-f0-9]{40}$`)
var simpleRef = regexp.MustCompile(`^refs/heads/[A-Za-z0-9._/-]{1,200}$`)
var decisionName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,79}$`)

type declaration struct {
	Version    int    `json:"version"`
	Repository string `json:"repository"`
	Nodes      []node `json:"nodes"`
}

type node struct {
	ID            string   `json:"id"`
	Match         string   `json:"match,omitempty"`
	HeadSHA       string   `json:"head_sha,omitempty"`
	BaseSHA       string   `json:"base_sha,omitempty"`
	BaseRef       string   `json:"base_ref,omitempty"`
	Prerequisites []string `json:"prerequisites"`
}

// Declaration is valid only after parsing trusted, opt-in operator config.
type Declaration struct {
	repository string
	nodes      map[string]node
}

// Parse requires the repository to have already been authorized by the caller.
// input must come from operator-controlled configuration, not a PR checkout
// or a request body. A v1 declaration never refers to another repository.
func Parse(repository string, input io.Reader) (Declaration, error) {
	if !validRepo(repository) {
		return Declaration{}, errors.New("invalid authorized dependency repository")
	}
	bounded := &io.LimitedReader{R: input, N: maxDeclarationBytes + 1}
	decoder := json.NewDecoder(bounded)
	decoder.DisallowUnknownFields()
	var cfg declaration
	if err := decoder.Decode(&cfg); err != nil {
		return Declaration{}, fmt.Errorf("invalid dependency declaration: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF || bounded.N == 0 {
		return Declaration{}, errors.New("dependency declaration must be one JSON object of at most 64 KiB")
	}
	if cfg.Version != 1 || !validRepo(cfg.Repository) || !strings.EqualFold(repository, cfg.Repository) || len(cfg.Nodes) > maxNodes {
		return Declaration{}, errors.New("unsupported dependency version, repository, or node count")
	}
	out := Declaration{repository: strings.ToLower(repository), nodes: make(map[string]node, len(cfg.Nodes))}
	edges := 0
	for _, n := range cfg.Nodes {
		if !validID(n.ID) || !validMatch(n) {
			return Declaration{}, errors.New("invalid dependency node identifier or match policy")
		}
		if _, exists := out.nodes[n.ID]; exists {
			return Declaration{}, errors.New("duplicate dependency node")
		}
		edges += len(n.Prerequisites)
		if edges > maxEdges {
			return Declaration{}, errors.New("too many dependency prerequisites")
		}
		for _, id := range n.Prerequisites {
			if !validID(id) {
				return Declaration{}, errors.New("invalid prerequisite identifier; cross-repository dependencies are unsupported")
			}
		}
		n.Prerequisites = append([]string{}, n.Prerequisites...)
		slices.Sort(n.Prerequisites)
		n.Prerequisites = slices.Compact(n.Prerequisites)
		out.nodes[n.ID] = n
	}
	return out, nil
}

// MaxLivePRs caps the upstream reads in one explicit observation request.
const MaxLivePRs = 12

// PRNumbers is the sorted list of declared pull requests. An observation
// cannot promote a PR absent from this set.
func (d Declaration) PRNumbers() []int {
	var numbers []int
	for id := range d.nodes {
		if n, ok := strings.CutPrefix(id, "pr:"); ok {
			// Parse has already verified the identifier and range.
			number, _ := strconv.Atoi(n)
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	return numbers
}

// VerifiedPR must be constructed by the backend after a successful scoped
// provider read. ObservedAt is the time of that read, not a PR event time or
// ticket update timestamp. A UI label or persisted last-seen state is not
// a VerifiedPR.
type VerifiedPR struct {
	Repository string
	Number     int
	State      string
	HeadSHA    string
	BaseSHA    string
	BaseRef    string // The provider's short branch name, e.g. "main".
	ObservedAt time.Time
}

// Record matches the report-only dependency preview graph contract. IDs are
// local to this declaration and must not be joined across repositories.
type Record struct {
	ID            string   `json:"id"`
	Type          string   `json:"type"`
	State         string   `json:"state"`
	Prerequisites []string `json:"prerequisites"`
	Reason        string   `json:"reason"`
}

// Resolve returns only visual evidence, never approval, readiness to execute,
// or a job-state transition. Missing and cyclic prerequisites stay unresolved
// even if an inconsistent snapshot says that a dependent PR already merged.
func (d Declaration) Resolve(prs []VerifiedPR, now time.Time) []Record {
	observations := make(map[string]VerifiedPR)
	duplicate := make(map[string]bool)
	for _, pr := range prs {
		id := "pr:" + strconv.Itoa(pr.Number)
		if _, exists := d.nodes[id]; !exists || !validRepo(pr.Repository) || !strings.EqualFold(d.repository, pr.Repository) {
			continue
		}
		if _, exists := observations[id]; exists {
			duplicate[id] = true
		}
		observations[id] = pr
	}
	ids := make([]string, 0, len(d.nodes))
	for id := range d.nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// Mark the actual cycle members, independently of evidence states.
	inCycle := make(map[string]bool)
	active := make(map[string]int)
	visited := make(map[string]bool)
	var trace func(string, []string)
	trace = func(id string, path []string) {
		if index, ok := active[id]; ok {
			for _, member := range path[index:] {
				inCycle[member] = true
			}
			return
		}
		n, exists := d.nodes[id]
		if !exists || visited[id] {
			return
		}
		active[id] = len(path)
		path = append(path, id)
		for _, predecessor := range n.Prerequisites {
			trace(predecessor, path)
		}
		delete(active, id)
		visited[id] = true
	}
	for _, id := range ids {
		trace(id, nil)
	}
	memo := make(map[string]Record, len(ids))
	var resolve func(string) Record
	resolve = func(id string) Record {
		if result, ok := memo[id]; ok {
			return result
		}
		n, exists := d.nodes[id]
		record := Record{ID: id, Type: "pull_request", State: "unknown", Prerequisites: append([]string{}, n.Prerequisites...)}
		if strings.HasPrefix(id, "decision:") {
			record.Type = "owner_decision"
		}
		pr, havePR := observations[id]
		baseRef := "refs/heads/" + pr.BaseRef
		switch {
		case !exists:
			record.Reason = "missing_declaration"
		case inCycle[id]:
			record.Reason = "dependency_cycle"
		case record.Type == "owner_decision":
			// The existing ticket gate history has no stable decision-instance
			// identity. Do not use it to satisfy a declared owner decision.
			record.Reason = "owner_decision_unverified"
		case duplicate[id]:
			record.Reason = "ambiguous_pr_observation"
		case !havePR:
			record.Reason = "missing_pr_observation"
		case now.IsZero() || pr.ObservedAt.IsZero() || pr.ObservedAt.After(now) || now.Sub(pr.ObservedAt) > maxObservationAge:
			record.Reason = "stale_pr_observation"
		case !sha.MatchString(pr.HeadSHA) || !sha.MatchString(pr.BaseSHA) || !validBaseRef(baseRef):
			record.Reason = "incomplete_pr_observation"
		case n.Match == "revision" && (n.HeadSHA != pr.HeadSHA || n.BaseSHA != pr.BaseSHA || n.BaseRef != baseRef):
			record.Reason = "pr_revision_mismatch"
		case pr.State == "OPEN":
			record.State, record.Reason = "open", "verified_pr_open"
		case pr.State != "MERGED":
			record.Reason = "pr_not_verified_merged"
		default:
			record.State, record.Reason = "resolved", "verified_pr_merged"
			for _, predecessor := range n.Prerequisites {
				if resolve(predecessor).State != "resolved" {
					record.State, record.Reason = "unknown", "unresolved_prerequisite"
					break
				}
			}
		}
		memo[id] = record
		return record
	}
	rows := make([]Record, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, resolve(id))
	}
	return rows
}

func validID(id string) bool {
	if number, ok := strings.CutPrefix(id, "pr:"); ok {
		value, err := strconv.ParseInt(number, 10, 32)
		return err == nil && value > 0 && number == strconv.FormatInt(value, 10)
	}
	name, ok := strings.CutPrefix(id, "decision:")
	return ok && decisionName.MatchString(name)
}

func validRepo(repo string) bool {
	if !repoName.MatchString(repo) {
		return false
	}
	owner, name, _ := strings.Cut(repo, "/")
	return owner != "." && owner != ".." && name != "." && name != ".."
}

// PR identity and exact-revision matching are distinct. An operator has to
// say explicitly which is acceptable; a typo never falls back to identity.
func validMatch(n node) bool {
	noRefs := n.HeadSHA == "" && n.BaseSHA == "" && n.BaseRef == ""
	if strings.HasPrefix(n.ID, "decision:") {
		return n.Match == "" && noRefs
	}
	switch n.Match {
	case "identity":
		return noRefs
	case "revision":
		return sha.MatchString(n.HeadSHA) && sha.MatchString(n.BaseSHA) && validBaseRef(n.BaseRef)
	default:
		return false
	}
}

// Deliberately use a conservative subset of canonical Git branch refs.
func validBaseRef(ref string) bool {
	if !simpleRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(ref, "refs/heads/"), "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
