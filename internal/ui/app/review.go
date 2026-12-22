package app

import (
	"log"
	"os/exec"
	"strings"
	"sync"

	"github.com/quanticstudios/pitwall/internal/gitenv"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// ghInstalled reports whether the gh CLI is on PATH; tests replace it.
// ponytail: looked up once, so gh installed while the window is open counts
// after a restart.
var ghInstalled = sync.OnceValue(func() bool {
	_, err := exec.LookPath("gh")
	return err == nil
})

// pagerScript runs the git command in "$@" at the top of the repository
// holding $1, into the user's pager: $GIT_PAGER, else core.pager from the
// global or system config, never the repository's, which this script would
// eval, else delta when installed, else less -R. LESS gains -R and loses -F, so a short diff
// stays until q closes the pane, unless the pager command sets -F itself.
const pagerScript = "unset " + gitenv.RepositoryVars + "\n" + `cd -- "$1" && cd -- "$(git rev-parse --show-toplevel)" || exit
shift
p=${GIT_PAGER:-$(git config --global core.pager || git config --system core.pager)}
if [ -z "$p" ]; then
	if command -v delta >/dev/null 2>&1; then p=delta; else p='less -R'; fi
fi
export LESS="$LESS -R -+F" DELTA_PAGER="${DELTA_PAGER:-less -R}"
"$@" | eval "$p"
`

// diffCmd is the argv of a pane showing, in the user's pager, the changes
// of the repository at dir from its merge base with base, the default
// branch's ref, to the work tree: of file only when it is not nil, as the
// side panel's Changes lists it. An untracked file shows whole.
func diffCmd(dir, base string, file *gitstat.FileStat) []string {
	cmd := []string{"sh", "-c", pagerScript, "sh", dir, "git", "-c", "core.fsmonitor=false", "-c", "color.ui=always", "diff"}
	switch {
	case file == nil:
		return append(cmd, "--merge-base", base)
	case file.Status == '?':
		return append(cmd, "--no-index", "--", "/dev/null", file.Path)
	}
	return append(cmd, "--merge-base", base, "--", file.Path)
}

// stageScript runs git add -p at the top of the repository holding $1,
// then git reset -p to take back a hunk staged by mistake.
const stageScript = "unset " + gitenv.RepositoryVars + "\n" + `cd -- "$1" && cd -- "$(git rev-parse --show-toplevel)" || exit
git add -p
git reset -p
`

// prScript pushes the branch at $1 when it has no upstream, never with
// force, then runs gh pr create --fill with the rest of the arguments,
// printing each command first.
const prScript = "unset " + gitenv.RepositoryVars + "\n" + `cd -- "$1" || exit
shift
if ! git rev-parse --verify --quiet '@{upstream}' >/dev/null 2>&1; then
	echo '$ git push -u origin HEAD'
	git push -u origin HEAD || exit
fi
echo "\$ gh pr create --fill $*"
exec gh pr create --fill "$@"
`

// prCmd is the argv of a tab opening a pull request for the branch at dir,
// into base when it is not "", else into gh's default.
func prCmd(dir, base string) []string {
	cmd := []string{"sh", "-c", prScript, "sh", dir}
	if b := prBase(base); b != "" {
		cmd = append(cmd, "--base", b)
	}
	return cmd
}

// prBase is the branch on origin that ref names: "feature" for
// "origin/feature" or "refs/heads/feature".
func prBase(ref string) string {
	return strings.TrimPrefix(gitstat.BranchName(ref), "origin/")
}

// baseOf is the base tab id's review diffs from: the one picked in its
// review view, else the default branch's ref.
func (n *nav) baseOf(st *model.State, id string) string {
	if b := n.pickOf(st, id); b != "" {
		return b
	}
	return st.Stats[id].Base
}

// review runs act, "diff_pager", "stage_terminal" or "create_pr", for tab
// id: the diff or git add -p in a pane beside the tab's panes, which q
// closes, or gh in a tab of its own
// in id's group, which stays when gh exits with its output on screen, and
// which a daemon restart never runs again. It returns nil when
// sidebar.ReviewBlocked says the tab cannot.
func (n *nav) review(st *model.State, id, act string) any {
	ws := findWorkspace(st, id)
	if ws == nil {
		return nil
	}
	diff, pr := sidebar.ReviewBlocked(st, *ws, ghInstalled())
	dir := st.LivePath(*ws) // where the branch stats come from
	switch {
	case act == "diff_pager" && diff == "":
		if id == n.workspace {
			n.expectPane(st)
		}
		return proto.OpenPane{WorkspaceID: id, Dir: layout.Horizontal, Cmd: diffCmd(dir, n.baseOf(st, id), nil)}
	case act == "stage_terminal" && diff == "":
		if id == n.workspace {
			n.expectPane(st)
		}
		return proto.OpenPane{WorkspaceID: id, Dir: layout.Horizontal, Cmd: []string{"sh", "-c", stageScript, "sh", dir}}
	case act == "create_pr" && pr == "":
		n.expectSession(st)
		return fromTab{ws.ID, proto.NewSession{Name: "PR " + ws.Branch, Cwd: dir, GroupID: ws.ProjectID, SessionID: ws.SessionID, Loose: ws.ProjectID == "", Cmd: prCmd(dir, n.pickOf(st, id))}}
	}
	log.Printf("%s on tab %s: %q %q", act, id, diff, pr)
	return nil
}

// fileDiff is the diff of path, relative to the repo root, in a pane
// beside tab id's panes, as the side panel's Changes opens one, or nil when
// sidebar.ReviewBlocked says the tab cannot show a diff.
// ponytail: an untracked path diffs as tracked, so its pane shows nothing;
// carry the file's status in model.Overlap if that matters.
func (n *nav) fileDiff(st *model.State, id, path string) any {
	ws := findWorkspace(st, id)
	if ws == nil {
		return nil
	}
	if diff, _ := sidebar.ReviewBlocked(st, *ws, false); diff != "" {
		log.Printf("file diff on tab %s: %q", id, diff)
		return nil
	}
	if id == n.workspace {
		n.expectPane(st)
	}
	return proto.OpenPane{WorkspaceID: id, Dir: layout.Horizontal, Cmd: diffCmd(st.LivePath(*ws), st.Stats[id].Base, &gitstat.FileStat{Path: path, Status: 'M'})}
}

// reviewBlocked is why the palette's view_diff, diff_pager,
// stage_terminal, create_pr, open_pr, merge_pr, merge_when_green, rerun_checks,
// send_failures, send_review or second_opinion cannot run on the open tab,
// "" when it can or for any other action.
func (n *nav) reviewBlocked(st *model.State, act string) string {
	if act == "second_opinion" {
		return opinionBlocked(st, findWorkspace(st, n.workspace), "")
	}
	if why, ok := n.prBlocked(st, act); ok {
		return why
	}
	if act != "view_diff" && act != "diff_pager" && act != "stage_terminal" && act != "create_pr" {
		return ""
	}
	ws := findWorkspace(st, n.workspace)
	if ws == nil {
		return "no tab"
	}
	diff, pr := sidebar.ReviewBlocked(st, *ws, ghInstalled())
	if act == "create_pr" {
		return pr
	}
	return diff
}
