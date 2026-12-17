package ghclient

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/owainlewis/machinist/internal/protocol"
)

// ReadBranchHead observes the current commit of one exact branch without
// downloading code, writing anything, or widening repository scope.
func (c *Client) ReadBranchHead(ctx context.Context, repository, branch string) (string, error) {
	if err := validRepository(repository); err != nil {
		return "", err
	}
	if branch == "" || protocol.ValidateBaseBranch(branch) != nil {
		return "", fmt.Errorf("invalid branch")
	}
	const operation = "read branch head"
	output, err := c.run(ctx, repository, operation, nil, "api", "--method", "GET", "repos/"+repository+"/git/ref/heads/"+url.PathEscape(branch))
	if err != nil {
		return "", err
	}
	var ref struct {
		Ref    string
		Object struct {
			Type string
			SHA  string
		}
	}
	if err := decode(operation, output, &ref); err != nil {
		return "", err
	}
	if ref.Ref != "refs/heads/"+branch || ref.Object.Type != "commit" || !commitSHAPattern.MatchString(ref.Object.SHA) {
		return "", &Error{Kind: ErrorMalformed, Operation: operation, Detail: "incomplete or mismatched branch evidence"}
	}
	return strings.ToLower(ref.Object.SHA), nil
}
