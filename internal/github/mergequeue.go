package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// ErrHeadMoved is EnqueuePullRequest's error when the pull request's head
// is no longer the commit the caller decided about: nothing was queued.
var ErrHeadMoved = errors.New("the pull request changed after the decision, so it wasn't added to the merge queue; it will be looked at again")

// enqueueEndpoint is the name the call is counted under (HourUse.Endpoints
// shows it as "POST graphql/enqueuePullRequest"), after the repository.
const enqueueEndpoint = "/graphql/enqueuePullRequest"

const enqueueMutation = `mutation($id: ID!, $head: GitObjectID!) {
  enqueuePullRequest(input: {pullRequestId: $id, expectedHeadOid: $head}) {
    mergeQueueEntry { id }
  }
}`

// graphqlURL is the GraphQL address for the client's base address: GitHub
// serves it at /graphql, and a GitHub Enterprise server (base ending
// /api/v3) at /api/graphql.
func (c *Client) graphqlURL() string {
	base := strings.TrimRight(c.BaseURL, "/")
	if rest, ok := strings.CutSuffix(base, "/api/v3"); ok {
		return rest + "/api/graphql"
	}
	return base + "/graphql"
}

// EnqueuePullRequest adds pull request number to the repository's merge
// queue, only if its head is still headSHA: GitHub refuses it
// (expectedHeadOid) when the pull request moved on, and the error is
// ErrHeadMoved. A headSHA that isn't a full commit SHA is refused before
// any call, so no other head is ever guessed. It needs the app's Pull
// requests permission to be "Read and write". It isn't retried.
//
// This is the one GraphQL call Mergepace makes: GitHub has no REST call
// for the merge queue. It goes through the client's limiter and call counts
// like every other call, under its own endpoint name.
func (c *Client) EnqueuePullRequest(ctx context.Context, owner, name string, number int, headSHA string) error {
	if !ValidRepo(owner, name) {
		return fmt.Errorf("github: bad repository %q/%q", owner, name)
	}
	if !isSHA(headSHA) {
		return errors.New("github: the merge queue needs the full commit the decision is about; none was given")
	}
	nodeID, err := c.pullNodeID(ctx, owner, name, number)
	if err != nil {
		return err
	}
	err = c.enqueue(ctx, owner, name, nodeID, headSHA)
	var he *Error
	var refused *queueRefusal
	if errors.As(err, &refused) || (errors.As(err, &he) && he.Status == http.StatusNotFound) {
		forgetNodeID(c.BaseURL, owner, name, number) // read again next time
	}
	return err
}

// nodeIDs keeps the pull requests' node IDs, which never change, so a
// repeat or a retry after a limit makes one call, not two. Bounded: when
// full, one entry is dropped.
var nodeIDs = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

const maxNodeIDs = 4096

func nodeKey(base, owner, name string, number int) string {
	return fmt.Sprintf("%s %s/%s#%d", base, strings.ToLower(owner), strings.ToLower(name), number)
}

// NotePullNodeID tells the client a pull request's node ID, as the code
// host's own events carry it (webhook payloads), so adding it to the
// merge queue needs no read first.
func (c *Client) NotePullNodeID(owner, name string, number int, nodeID string) {
	if nodeID == "" {
		return
	}
	nodeIDs.Lock()
	defer nodeIDs.Unlock()
	if len(nodeIDs.m) >= maxNodeIDs {
		for k := range nodeIDs.m {
			delete(nodeIDs.m, k)
			break
		}
	}
	nodeIDs.m[nodeKey(c.BaseURL, owner, name, number)] = nodeID
}

func forgetNodeID(base, owner, name string, number int) {
	nodeIDs.Lock()
	delete(nodeIDs.m, nodeKey(base, owner, name, number))
	nodeIDs.Unlock()
}

// pullNodeID is the pull request's node ID: the one kept, else the REST
// read's node_id.
func (c *Client) pullNodeID(ctx context.Context, owner, name string, number int) (string, error) {
	nodeIDs.Lock()
	id := nodeIDs.m[nodeKey(c.BaseURL, owner, name, number)]
	nodeIDs.Unlock()
	if id != "" {
		return id, nil
	}
	var pr struct {
		NodeID string `json:"node_id"`
	}
	if err := c.get(ctx, fmt.Sprintf("%s/pulls/%d", repoPath(owner, name), number), &pr); err != nil {
		return "", err
	}
	if pr.NodeID == "" {
		return "", errors.New("github: GitHub didn't say the pull request's ID, so it can't be added to the merge queue")
	}
	c.NotePullNodeID(owner, name, number, pr.NodeID)
	return pr.NodeID, nil
}

// enqueue sends the mutation.
func (c *Client) enqueue(ctx context.Context, owner, name, nodeID, headSHA string) error {
	msg, err := c.graphql(ctx, owner, name, enqueueEndpoint, enqueueMutation, map[string]any{"id": nodeID, "head": headSHA}, nil)
	if err != nil {
		return err
	}
	if msg == "" {
		return nil
	}
	low := strings.ToLower(msg)
	if strings.Contains(low, "head branch was modified") || strings.Contains(low, "expected head") || strings.Contains(low, "expectedheadoid") {
		return ErrHeadMoved
	}
	return &queueRefusal{msg}
}

// graphql sends one GraphQL mutation for a repository through the client's
// limiter and call counts, counted under endpoint (after the repository).
// It isn't retried. A non-2xx answer is an error (*Error, or the limit's
// own); an error GraphQL reports inside a 2xx answer comes back as msg (the
// first one, cut to 300 characters) with a nil error. Otherwise the "data"
// object is decoded into data when it isn't nil.
func (c *Client) graphql(ctx context.Context, owner, name, endpoint, query string, vars map[string]any, data any) (msg string, err error) {
	in := struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{query, vars}
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	via := repoPath(owner, name)
	if err := c.before(ctx, via); err != nil {
		return "", err
	}
	req, err := c.newRequestVia(ctx, http.MethodPost, "/graphql", via, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	if u, err := url.Parse(c.graphqlURL()); err == nil {
		req.URL = u
	}
	release, err := c.acquire(ctx, via)
	if err != nil {
		return "", err
	}
	defer release()
	c.noteWrite(via)
	counted := via + endpoint
	resp, err := c.roundTrip(ctx, c.infoFor(counted), req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		if lerr := c.after(ctx, counted, resp, buf); lerr != nil {
			return "", lerr
		}
		return "", &Error{Status: resp.StatusCode, Path: "/graphql", Body: strings.TrimSpace(string(buf))}
	}
	c.after(ctx, counted, resp, nil)
	var out struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out); err != nil {
		return "", err
	}
	if len(out.Errors) > 0 {
		msg = out.Errors[0].Message
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return msg, nil
	}
	if data != nil {
		if err := json.Unmarshal(out.Data, data); err != nil {
			return "", err
		}
	}
	return "", nil
}

// queueRefusal is GitHub's own refusal of the mutation (an error in the
// GraphQL answer): the kept node ID may be the cause, so it is read again.
type queueRefusal struct{ msg string }

func (e *queueRefusal) Error() string {
	return "github: the merge queue refused the pull request: " + e.msg
}
