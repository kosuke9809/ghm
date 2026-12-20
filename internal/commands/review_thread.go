package commands

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// threadTarget is a review thread that a command writes to, with the pull
// request it is on and the REST ids of its comments, oldest first.
type threadTarget struct {
	reviewThread
	PullRequest struct {
		Number     int
		Repository struct {
			Name  string
			Owner login
		}
	}
	CommentIDs connection[commentID]
}

type commentID struct{ FullDatabaseID string }

const (
	threadTargetSelection = reviewThreadSelection +
		` commentIds:comments(first:100){nodes{fullDatabaseId}} pullRequest{number repository{name owner{login}}}`
	threadQuery = `query($id:ID!){node(id:$id){__typename ...on PullRequestReviewThread{` + threadTargetSelection + `}}}`

	resolveThreadMutation = `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{` + reviewThreadSelection + `}}}`
)

const threadArgHelp = "The thread is the id that `ghm review comments` prints, or the URL of any comment in it, a reply included."

func (t threadTarget) repo() string {
	return t.PullRequest.Repository.Owner.Login + "/" + t.PullRequest.Repository.Name
}

// commentFragment matches the end of a review comment's URL, as GitHub links
// to it from the conversation (#discussion_r1) and from the diff (#r1).
var commentFragment = regexp.MustCompile(`^(?:discussion_)?r(\d+)$`)

// findThread finds the review thread arg names by its id or by the URL of one
// of its comments, and makes it the target of the audit log.
func (a *app) findThread(ctx context.Context, arg string) (threadTarget, *github.Client, error) {
	pr, isRef, err := parseRef(arg, "pull")
	if err != nil {
		return threadTarget{}, nil, err
	}
	comment := ""
	if isRef {
		u, _ := url.Parse(arg)
		m := commentFragment.FindStringSubmatch(u.Fragment)
		if m == nil {
			return threadTarget{}, nil, notAThread(fmt.Sprintf("%q names a pull request, not a review thread", arg))
		}
		comment = m[1]
	}
	base, c, err := a.baseClient(ctx, pr.base)
	if err != nil {
		return threadTarget{}, nil, err
	}
	var t threadTarget
	if isRef {
		t, err = threadOfComment(ctx, prTarget{base, c, pr.number}, comment)
	} else {
		t, err = threadByID(ctx, c, arg)
	}
	if err != nil {
		return threadTarget{}, nil, err
	}
	// An id finds a thread in any repository, and the command writes there.
	if !isRef && !strings.EqualFold(t.repo(), base.String()) {
		return threadTarget{}, nil, output.UsageError(fmt.Sprintf("review thread %s is in %s, not in %s", arg, t.repo(), base),
			fmt.Sprintf("pass -R %s to write there", t.repo()))
	}
	a.log.Repo, a.log.Target = t.repo(), "#"+strconv.Itoa(t.PullRequest.Number)
	return t, c, nil
}

func notAThread(message string) error {
	return output.UsageError(message, "pass an id from `ghm review comments --json id`, "+
		"or a comment's URL such as https://github.com/OWNER/REPO/pull/123#discussion_r456")
}

func threadByID(ctx context.Context, c *github.Client, id string) (threadTarget, error) {
	var data struct {
		Node struct {
			Typename string `json:"__typename"`
			threadTarget
		}
	}
	if err := ghclient.GraphQL(ctx, c, threadQuery, map[string]any{"id": id}, &data); err != nil {
		return threadTarget{}, err
	}
	if data.Node.Typename != "PullRequestReviewThread" {
		return threadTarget{}, notAThread(fmt.Sprintf("%q is the id of a %s, not of a review thread", id, data.Node.Typename))
	}
	return data.Node.threadTarget, nil
}

// threadOfComment looks through the threads of pr, because GitHub has no link
// from a comment to its thread.
func threadOfComment(ctx context.Context, pr prTarget, comment string) (threadTarget, error) {
	threads, err := listThreads[threadTarget](ctx, pr, threadTargetSelection)
	if err != nil {
		return threadTarget{}, err
	}
	i := slices.IndexFunc(threads, func(t threadTarget) bool { return slices.Contains(t.CommentIDs.Nodes, commentID{comment}) })
	if i < 0 {
		return threadTarget{}, &output.Error{Code: output.NotFound, Kind: "not_found",
			Message: fmt.Sprintf("no review comment %s on pull request #%d of %s", comment, pr.number, pr.base),
			Hint:    "list the threads with `ghm review comments --all`"}
	}
	return threads[i], nil
}

// threadReply is a comment added to the review thread with the id thread.
type threadReply struct {
	thread string
	github.PullRequestComment
}

var threadReplyFields = []output.Field[*threadReply]{
	{Name: "threadId", Get: func(r *threadReply) any { return r.thread }},
	{Name: "url", Get: func(r *threadReply) any { return r.GetHTMLURL() }},
	{Name: "author", Get: func(r *threadReply) any { return login{r.GetUser().GetLogin()} }},
	{Name: "body", Get: func(r *threadReply) any { return r.GetBody() }},
	{Name: "createdAt", Get: func(r *threadReply) any { return r.GetCreatedAt() }},
}

func newReviewReply(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reply {<thread-id> | <comment-url>}",
		Short: "Reply in a review thread",
		Long: "Add a reply to a review thread and print the reply's URL. " + threadArgHelp + "\n\n" +
			"Without --body or --body-file, ask for one line of text at the terminal. Without a terminal, exit 2.\n\n" +
			"A reply leaves the thread unresolved; `ghm review resolve` resolves it. " +
			"Each run adds a reply, even when the same text is there already.",
		Example: "  ghm review comments --json id,path,line,body\n" +
			"  ghm review reply PRRT_kwDOabc --body \"Fixed in 1a2b3c4\"\n" +
			"  ghm review reply https://github.com/owner/repo/pull/123#discussion_r456 --body-file answer.md\n" +
			"  ghm review reply PRRT_kwDOabc --body \"Fixed\" --json url\n" +
			"  ghm review reply PRRT_kwDOabc --body \"Fixed\" --dry-run",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, threadReplyFields)
	flags := bindBody(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		body, err := a.commentBody(cmd, flags)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		t, c, err := a.findThread(ctx, args[0])
		if err != nil {
			return err
		}
		if len(t.CommentIDs.Nodes) == 0 {
			return fmt.Errorf("GitHub returned no comments for review thread %s", t.ID)
		}
		posted := threadReply{thread: t.ID}
		if _, err := a.send(ctx, c, request{Method: http.MethodPost,
			Path: fmt.Sprintf("repos/%s/pulls/%d/comments/%s/replies", t.repo(), t.PullRequest.Number, t.CommentIDs.Nodes[0].FullDatabaseID),
			Body: map[string]any{"body": body}}, &posted.PullRequestComment); err != nil || a.dryRun {
			return err
		}
		a.log.Result.URL = posted.GetHTMLURL()
		if out.JSON() {
			return out.Print(a.io, &posted)
		}
		fmt.Fprintln(a.io.Out, posted.GetHTMLURL())
		return nil
	}
	return cmd
}

func newReviewResolve(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resolve {<thread-id> | <comment-url>}",
		Short: "Resolve a review thread",
		Long: "Mark a review thread as resolved and print its URL. " + threadArgHelp + "\n\n" +
			"A thread that is resolved already is left as it is, and that is a success. " +
			"--json prints the thread with the fields of `ghm review comments`.",
		Example: "  ghm review comments --json id,path,line,body\n" +
			"  ghm review resolve PRRT_kwDOabc\n" +
			"  ghm review resolve https://github.com/owner/repo/pull/123#discussion_r456\n" +
			"  ghm review resolve PRRT_kwDOabc --json id,isResolved\n" +
			"  ghm review resolve PRRT_kwDOabc --dry-run",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, reviewThreadFields)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, c, err := a.findThread(ctx, args[0])
		if err != nil {
			return err
		}
		thread := t.reviewThread
		if thread.IsResolved {
			fmt.Fprintln(a.io.Err, "the thread is already resolved")
		} else {
			a.log.Result.URL = thread.first().URL
			var data struct{ ResolveReviewThread struct{ Thread reviewThread } }
			if err := a.mutate(ctx, c, resolveThreadMutation, map[string]any{"id": thread.ID}, &data); err != nil {
				return err
			}
			thread = data.ResolveReviewThread.Thread
		}
		if a.dryRun {
			return nil
		}
		if out.JSON() {
			return out.Print(a.io, thread)
		}
		fmt.Fprintln(a.io.Out, thread.first().URL)
		return nil
	}
	return cmd
}
