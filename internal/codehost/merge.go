package codehost

// This file asks the host to merge a pull request, and reads the two facts
// that a merge is held to: where a branch stands, and what a commit holds.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// squashMethod is the one way saasy merges: the commit it makes has one
// parent, which a check of the merge goes by.
const squashMethod = "squash"

// Merger is a host that the daemon merges on. It stands apart from Host so
// that nothing which holds a Host alone can merge.
type Merger interface {
	// Verdicts are all the submitted reviews of pull request number, with
	// ForAPerson where the host holds more than are read and Young where one
	// was left out as under a minute old, as Host.Reviews gives them. No
	// standing is asked and no inline comment read, so both are empty.
	Verdicts(ctx context.Context, repo Repo, number int) (ReviewList, error)
	// BranchHead is the commit that branch of repo stands at now.
	BranchHead(ctx context.Context, repo Repo, branch string) (string, error)
	// CommitObject is the commit id of repo as the host holds it.
	CommitObject(ctx context.Context, repo Repo, id string) (CommitObject, error)
	// Merge asks for the squash s of pull request number of repo. A nil error
	// says that the host took it, and not what it made: nothing in the call
	// holds the base to a commit, so the caller reads the pull request again.
	// An answer that refuses is an *AnswerError, or a *ThrottledError for the
	// host's rate limit; after any other error the merge may have been made.
	Merge(ctx context.Context, repo Repo, number int, s Squash) error
}

var _ Merger = (*GitHub)(nil)

// CommitObject is what a commit holds: the ID of its tree, which two commits
// share when their files are the same, and its parents in order.
type CommitObject struct {
	Tree    string
	Parents []string
}

// Squash is one merge to ask for. The host refuses it where the pull
// request's head is not Head. Title is one line, the squash's subject, and
// Message its whole body.
type Squash struct {
	Head    string
	Title   string
	Message string
}

func (g *GitHub) Verdicts(ctx context.Context, repo Repo, number int) (ReviewList, error) {
	path, what, cred, err := g.pull(ctx, repo, number, "reading the verdicts on")
	if err != nil {
		return ReviewList{}, err
	}
	all, read, more, err := g.listReviews(ctx, path, cred.Token, what)
	if err != nil {
		return ReviewList{}, err
	}
	reviews, young, _ := afterMark(all, "", read.Add(-reviewAge))
	return ReviewList{Reviews: reviews, ForAPerson: more, Young: young}, nil
}

// BranchHead reads GET /repos/{o}/{r}/git/ref/heads/{branch}, under Contents
// read.
func (g *GitHub) BranchHead(ctx context.Context, repo Repo, branch string) (string, error) {
	if !validRef(branch) {
		return "", fmt.Errorf("reading where a branch of %s stands: %q is not a plain branch name", repo, branch)
	}
	what := fmt.Sprintf("reading where %s of %s stands", branch, repo)
	var ref struct {
		Ref    string `json:"ref"`
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	if err := g.gitObject(ctx, repo, "ref/heads/"+branch, what, "the branch", &ref); err != nil {
		return "", err
	}
	if ref.Ref != "refs/heads/"+branch || ref.Object.Type != "commit" || !shaRe.MatchString(ref.Object.SHA) {
		return "", fmt.Errorf("%s: GitHub answered 200 with no commit of the branch that saasy can read", what)
	}
	return ref.Object.SHA, nil
}

// CommitObject reads GET /repos/{o}/{r}/git/commits/{id}, under Contents read.
func (g *GitHub) CommitObject(ctx context.Context, repo Repo, id string) (CommitObject, error) {
	if !shaRe.MatchString(id) {
		return CommitObject{}, fmt.Errorf("reading a commit of %s: %q is not a commit's ID", repo, clip(id))
	}
	what := fmt.Sprintf("reading commit %s of %s", id, repo)
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := g.gitObject(ctx, repo, "commits/"+id, what, "the commit", &commit); err != nil {
		return CommitObject{}, err
	}
	out := CommitObject{Tree: commit.Tree.SHA}
	whole := commit.SHA == id && shaRe.MatchString(out.Tree)
	for _, p := range commit.Parents {
		out.Parents = append(out.Parents, p.SHA)
		whole = whole && shaRe.MatchString(p.SHA)
	}
	if !whole {
		return CommitObject{}, fmt.Errorf("%s: GitHub answered 200 with no commit that saasy can read", what)
	}
	return out, nil
}

// gitObject reads what repo holds at path under /repos/{o}/{r}/git/ into out.
// thing is what a 404 says is not there.
func (g *GitHub) gitObject(ctx context.Context, repo Repo, path, what, thing string, out any) error {
	if err := g.serves(repo); err != nil {
		return err
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return err
	}
	res, err := g.request(ctx, http.MethodGet, "repos/"+repo.String()+"/git/"+path, nil, jsonAccept, cred.Token, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusOK || res.Cut {
		return g.unansweredOf(what, thing, res)
	}
	if err := json.Unmarshal(res.Body, out); err != nil {
		return fmt.Errorf("%s: GitHub answered 200 with a body that saasy cannot read: %s", what, undecoded(err))
	}
	return nil
}

// undecoded is why a body did not decode, without the decoder's own words,
// which repeat what the host sent.
func undecoded(err error) string {
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		return fmt.Sprintf("it is no JSON at byte %d of it", syntax.Offset)
	case errors.As(err, &typed) && typed.Field != "":
		return fmt.Sprintf("its %s is of another type, at byte %d of it", typed.Field, typed.Offset)
	case errors.As(err, &typed):
		return "it is no JSON object"
	}
	return "it does not decode"
}

// Merge sends PUT /repos/{o}/{r}/pulls/{n}/merge, and takes a 200 alone: a
// 202, which GitHub's newer call answers before it has merged, is no merge.
func (g *GitHub) Merge(ctx context.Context, repo Repo, number int, s Squash) error {
	path, what, cred, err := g.pull(ctx, repo, number, "merging")
	if err != nil {
		return err
	}
	if !shaRe.MatchString(s.Head) || strings.TrimSpace(s.Title) == "" || strings.ContainsAny(s.Title, "\r\n") || strings.TrimSpace(s.Message) == "" {
		return fmt.Errorf("%s: a merge names the head's commit, a subject of one line, and a message", what)
	}
	body, err := json.Marshal(map[string]string{"sha": s.Head, "merge_method": squashMethod, "commit_title": s.Title, "commit_message": s.Message})
	if err != nil {
		return err
	}
	res, err := g.request(ctx, http.MethodPut, path+"/merge", nil, jsonAccept, cred.Token, body)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusOK {
		return g.unanswered(what, res)
	}
	return nil
}
