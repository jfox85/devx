package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jfox85/devx/internal/filelock"
)

// devxOwnPaths are the files DevX itself puts in a project folder. They are
// hidden from git through .git/info/exclude, never through .gitignore.
var devxOwnPaths = []string{".worktrees/", ".devx/archive/", ".devx/updatecheck.json"}

// tidyLargeFile is the size above which an untracked file is left in place:
// a copy in git history would be there for good.
const tidyLargeFile = 50 << 20

// ErrTidyRefused marks a tidy that stopped before changing any file.
var ErrTidyRefused = errors.New("nothing was changed")

// TidyKept is an untracked file or folder that tidying leaves where it is.
type TidyKept struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// Ignore is the .gitignore line suggested for it, if any.
	Ignore string `json:"ignore,omitempty"`
}

// TidyPlan describes what tidying a project folder would do.
type TidyPlan struct {
	Path          string     `json:"path"`
	Branch        string     `json:"branch"` // empty when HEAD is detached
	DefaultBranch string     `json:"default_branch"`
	Save          []string   `json:"save"` // moved to a rescue branch
	Kept          []TidyKept `json:"kept"`
	Unpushed      int        `json:"unpushed"` // commits on the local default branch only
	Behind        int        `json:"behind"`   // commits on origin the checkout lacks, as last fetched
	// Blocked says why the folder cannot be tidied at all.
	Blocked string `json:"blocked,omitempty"`
	// InUse names what is running in the folder; the owner may override it.
	InUse string `json:"in_use,omitempty"`
	// Token identifies the state this plan was made from.
	Token string `json:"token"`

	base    string
	head    string
	tracked map[string]bool // changed tracked paths, also in Save
	add     []string        // the part of Save that git add must look at
}

// Needed reports whether tidying would do anything to files or branches.
func (p *TidyPlan) Needed() bool {
	return len(p.Save) > 0 || p.Unpushed > 0 || p.Behind > 0 || p.Branch != p.DefaultBranch
}

// IgnoreLines are the suggested .gitignore lines.
func (p *TidyPlan) IgnoreLines() []string {
	var lines []string
	for _, k := range p.Kept {
		if k.Ignore != "" {
			lines = append(lines, k.Ignore)
		}
	}
	return lines
}

// TidyOptions are the owner's choices for one tidy.
type TidyOptions struct {
	Token      string // refuse if the folder no longer matches this plan
	InUseOK    bool   // go ahead although something runs in the folder
	IgnoreKept bool   // hide the suggested files through .git/info/exclude
}

// TidyResult is what a tidy did.
type TidyResult struct {
	Branches []string `json:"branches"` // rescue branches made, the one with the files first
	Warnings []string `json:"warnings"`
	// ReviewPrompt is a first prompt for an agent that sorts the leftovers
	// out, in a session named ReviewName. Empty when nothing needs a review.
	ReviewPrompt string `json:"review_prompt,omitempty"`
	ReviewName   string `json:"review_name,omitempty"`
}

// PlanTidy looks at the project folder and changes nothing. bootstrap lists
// the files DevX copies from the folder into new sessions, which must stay.
func PlanTidy(repoPath, defaultBranch string, bootstrap []string) (*TidyPlan, error) {
	root, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		return nil, err
	}
	top, err := runBaseGit(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(top); err != nil || resolved != root {
		return nil, fmt.Errorf("%s is not the top folder of a git repository", repoPath)
	}
	p := &TidyPlan{Path: root, Save: []string{}, Kept: []TidyKept{}, tracked: map[string]bool{}}
	if p.head, err = runBaseGit(root, "rev-parse", "--verify", "HEAD"); err != nil {
		return nil, err
	}
	if p.Branch, err = runBaseGit(root, "branch", "--show-current"); err != nil {
		return nil, err
	}
	p.DefaultBranch = resolveDefaultBranch(root, defaultBranch)
	block := func(format string, args ...any) {
		if p.Blocked == "" {
			p.Blocked = fmt.Sprintf(format, args...)
		}
	}

	p.base = "refs/remotes/origin/" + p.DefaultBranch
	if _, err := runBaseGit(root, "rev-parse", "--verify", "--quiet", p.base+"^{commit}"); err != nil {
		block("origin/%s does not exist, so there is no version to return to", p.DefaultBranch)
	}
	localDefault, _ := runBaseGit(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.DefaultBranch)
	if localDefault != "" && p.Blocked == "" {
		count, err := runBaseGit(root, "rev-list", "--count", p.base+"..refs/heads/"+p.DefaultBranch)
		if err != nil {
			return nil, err
		}
		_, _ = fmt.Sscan(count, &p.Unpushed)
	}
	if p.Blocked == "" {
		count, err := runBaseGit(root, "rev-list", "--count", "HEAD.."+p.base)
		if err != nil {
			return nil, err
		}
		_, _ = fmt.Sscan(count, &p.Behind)
	}
	if p.Branch != p.DefaultBranch {
		used, where, err := IsWorktreeCheckedOut(root, p.DefaultBranch)
		if err != nil {
			return nil, err
		}
		if used {
			block("%s is checked out in %s", p.DefaultBranch, where)
		}
	}
	for file, what := range map[string]string{
		"MERGE_HEAD": "a merge", "rebase-merge": "a rebase", "rebase-apply": "a rebase",
		"CHERRY_PICK_HEAD": "a cherry-pick", "REVERT_HEAD": "a revert", "BISECT_LOG": "a bisect", "index.lock": "another git command",
	} {
		if path, err := gitPath(root, file); err != nil {
			return nil, err
		} else if _, err := os.Lstat(path); err == nil {
			block("%s is in progress there", what)
		}
	}
	if err := blockHiddenEdits(root, block); err != nil {
		return nil, err
	}

	status, err := runBaseGit(root, "status", "--porcelain=v2", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	saved := map[string]bool{}
	save := func(path string) {
		if !saved[path] {
			saved[path] = true
			p.Save = append(p.Save, path)
		}
	}
	var untracked []string
	for _, entry := range strings.Split(status, "\x00") {
		switch {
		case entry == "":
		case strings.HasPrefix(entry, "? "):
			untracked = append(untracked, entry[2:])
		case strings.HasPrefix(entry, "1 "):
			f := strings.SplitN(entry, " ", 9)
			if len(f) != 9 {
				return nil, fmt.Errorf("unexpected git status line %q", entry)
			}
			path := f[8]
			p.tracked[path] = true
			save(path)
			if f[1][0] != 'D' { // already gone from the index otherwise
				p.add = append(p.add, path)
			}
			if f[2] != "N..." {
				block("the submodule %s has changes", path)
			}
			if looksSecret(path) {
				block("%s has changes, is tracked by git and looks like it holds secrets; commit or undo that yourself first", path)
			}
			if replacedByOtherKind(root, path) {
				block("%s was replaced by something of another kind (a file by a folder, or the reverse)", path)
			}
		case strings.HasPrefix(entry, "u "):
			block("there are unresolved merge conflicts")
		default:
			return nil, fmt.Errorf("unexpected git status line %q", entry)
		}
	}
	seenKept := map[string]bool{}
	for _, path := range untracked {
		if isDevxOwn(path) {
			continue
		}
		kept := keepInPlace(root, path, bootstrap)
		if kept == nil {
			save(path)
			p.add = append(p.add, path)
			continue
		}
		if p.tracked[path] {
			block("%s is deleted in git but still in the folder", path)
		}
		if !seenKept[kept.Path] {
			seenKept[kept.Path] = true
			p.Kept = append(p.Kept, *kept)
		}
	}
	if p.Blocked == "" {
		path, err := inTheWay(root, p.base, saved)
		if err != nil {
			return nil, err
		}
		if path != "" {
			block("%s stays in the folder, but origin/%s has something of its own there; move or rename yours first", path, p.DefaultBranch)
		}
	}
	p.InUse = folderUsers(root)

	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%s\x00%s\x00%s\x00", p.head, p.Branch, localDefault, status)
	for _, path := range p.Save {
		if info, err := os.Lstat(filepath.Join(root, path)); err == nil {
			fmt.Fprintf(sum, "%s\x00%d\x00%d\x00", path, info.Size(), info.ModTime().UnixNano())
		}
	}
	p.Token = hex.EncodeToString(sum.Sum(nil))
	return p, nil
}

// Tidy saves the folder's leftovers on local rescue branches and puts the
// folder on the latest default branch. Nothing is removed before the saved
// copy has been compared with the files on disk. An error wrapping
// ErrTidyRefused means no file was touched.
func Tidy(repoPath, defaultBranch string, bootstrap []string, opts TidyOptions) (*TidyResult, error) {
	refuse := func(err error) (*TidyResult, error) { return nil, fmt.Errorf("%w: %w", ErrTidyRefused, err) }

	lockPath, err := gitPath(repoPath, "devx-tidy.lock")
	if err != nil {
		return refuse(err)
	}
	lock, err := filelock.Acquire(lockPath)
	if err != nil {
		return refuse(err)
	}
	defer lock.Release()

	res := &TidyResult{Branches: []string{}, Warnings: []string{}}
	if err := RefreshOrigin(repoPath, defaultBranch, 30*time.Second); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("could not fetch from origin, using the last fetched version: %v", err))
	}
	p, err := PlanTidy(repoPath, defaultBranch, bootstrap)
	if err != nil {
		return refuse(err)
	}
	root := p.Path
	switch {
	case p.Blocked != "":
		return refuse(errors.New(p.Blocked))
	case opts.Token != "" && opts.Token != p.Token:
		return refuse(errors.New("the folder changed since the preview; look at it again"))
	case p.InUse != "" && !opts.InUseOK:
		return refuse(fmt.Errorf("the folder is in use: %s", p.InUse))
	}

	// Save first. Up to the "point of no return" below only new git objects
	// and new branches are made.
	tip, err := rescueCommit(p)
	if err != nil {
		return refuse(err)
	}
	needTip := tip != p.head
	if !needTip && p.Branch == "" {
		refs, err := runBaseGit(root, "for-each-ref", "--contains", p.head, "refs/heads", "refs/remotes")
		if err != nil {
			return refuse(err)
		}
		needTip = refs == "" // commits only the detached HEAD can reach
	}
	if p.Branch == p.DefaultBranch && p.Unpushed > 0 {
		needTip = true
	}
	if needTip {
		name, err := newRescueBranch(root, tip)
		if err != nil {
			return refuse(err)
		}
		res.Branches = append(res.Branches, name)
	}
	if p.Branch != p.DefaultBranch && p.Unpushed > 0 {
		name, err := newRescueBranch(root, "refs/heads/"+p.DefaultBranch)
		if err != nil {
			return refuse(err)
		}
		res.Branches = append(res.Branches, name)
	}
	again, err := PlanTidy(repoPath, defaultBranch, bootstrap)
	if err == nil && again.Token != p.Token {
		err = errors.New("something wrote to the folder while it was being saved")
	}
	if err == nil && again.Blocked != "" {
		err = errors.New(again.Blocked)
	}
	if err == nil && again.InUse != "" && !opts.InUseOK {
		err = fmt.Errorf("the folder is in use: %s", again.InUse)
	}
	if err == nil {
		err = verifySaved(p, tip)
	}
	// Files are moved aside, not deleted: a program may write to one after this
	// check, or still have it open, and that version is on no branch.
	var aside string
	if err == nil {
		aside, err = newAsideFolder(root)
	}
	if err != nil {
		for _, name := range res.Branches {
			_, _ = runBaseGit(root, "update-ref", "-d", "refs/heads/"+name)
		}
		return refuse(err)
	}

	// Point of no return: everything below is on a rescue branch by now.
	partial := func(err error) (*TidyResult, error) {
		return res, fmt.Errorf("the folder is only partly tidied (saved on: %s): %w", strings.Join(res.Branches, ", "), err)
	}
	for _, path := range p.Save {
		full := filepath.Join(root, path)
		if _, err := os.Lstat(full); os.IsNotExist(err) {
			continue
		}
		target := filepath.Join(aside, path)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return partial(err)
		}
		if err := os.Rename(full, target); err != nil {
			return partial(err)
		}
	}
	if len(p.tracked) > 0 {
		if _, err := runBaseGit(root, "reset", "--hard", "HEAD"); err != nil {
			return partial(err)
		}
	}
	for _, path := range p.Save {
		if p.tracked[path] {
			continue
		}
		full := filepath.Join(root, path)
		// Drop folders this emptied; Remove refuses any that are not empty.
		for dir := filepath.Dir(full); dir != root && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
		}
	}
	if _, err := runBaseGit(root, "-c", "core.hooksPath=/dev/null", "checkout", "--no-overwrite-ignore", "-B", p.DefaultBranch, p.base); err != nil {
		return partial(err)
	}

	if err := HideDevxFiles(root); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
	lines := p.IgnoreLines()
	if opts.IgnoreKept {
		if err := addExcludes(root, lines); err != nil {
			res.Warnings = append(res.Warnings, err.Error())
		}
	}
	res.ReviewPrompt = reviewPrompt(p, res.Branches, lines)
	if len(res.Branches) > 0 {
		res.ReviewName = res.Branches[0]
	}
	return res, nil
}

// asideKeptFor is how long files a tidy moved aside stay in the git folder.
const asideKeptFor = 30 * 24 * time.Hour

// newAsideFolder makes a folder for the originals of one tidy, inside the git
// folder so moving there is a rename, and drops those of long ago.
func newAsideFolder(root string) (string, error) {
	parent, err := gitPath(root, "devx-tidied")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadDir(parent); err == nil {
		for _, entry := range old {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > asideKeptFor {
				_ = os.RemoveAll(filepath.Join(parent, entry.Name()))
			}
		}
	}
	aside, err := os.MkdirTemp(parent, time.Now().Format("2006-01-02")+"-*")
	if err != nil {
		return "", err
	}
	// The git folder can be on another disk, where files cannot be moved to.
	probe, err := os.MkdirTemp(root, ".devx-tidy-*")
	if err != nil {
		return "", err
	}
	if err := os.Rename(probe, filepath.Join(aside, filepath.Base(probe))); err != nil {
		_ = os.Remove(probe)
		return "", fmt.Errorf("files cannot be moved into the git folder: %w", err)
	}
	return aside, os.Remove(filepath.Join(aside, filepath.Base(probe)))
}

// inTheWay finds a file or folder that tidying leaves in place, ignored ones
// included, where base has a path HEAD lacks: the checkout would refuse.
func inTheWay(root, base string, saved map[string]bool) (string, error) {
	added, err := runBaseGit(root, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", "HEAD", base)
	if err != nil {
		return "", err
	}
	for _, path := range strings.Split(added, "\x00") {
		for at := path; at != "" && at != "."; at = filepath.ToSlash(filepath.Dir(at)) {
			info, err := os.Lstat(filepath.Join(root, at))
			if err != nil || (at != path && info.IsDir()) || saved[at] {
				continue
			}
			// Tracked here (perhaps in other case): git replaces it itself.
			tracked, err := runBaseGit(root, "ls-files", "-z", "--", ":(top,literal,icase)"+at)
			if err != nil {
				return "", err
			}
			if tracked == "" {
				return at, nil
			}
		}
	}
	return "", nil
}

// rescueCommit commits p.Save on top of HEAD without touching the folder, the
// index or any branch, and returns the commit. With nothing to save that is
// HEAD itself. Staged content that differs from the file gets its own commit.
func rescueCommit(p *TidyPlan) (string, error) {
	if len(p.Save) == 0 {
		return p.head, nil
	}
	index, err := gitPath(p.Path, "index")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "devx-tidy-index-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	src, err := os.Open(index)
	if err != nil {
		_ = tmp.Close()
		return "", err
	}
	_, err = io.Copy(tmp, src)
	_ = src.Close()
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	git := func(stdin string, args ...string) (string, error) {
		return runGitWith(p.Path, gitRun{env: []string{"GIT_INDEX_FILE=" + tmp.Name(), "GIT_LITERAL_PATHSPECS=1"}, stdin: stdin, timeout: 5 * time.Minute}, args...)
	}
	headTree, err := git("", "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	staged, err := git("", "write-tree")
	if err != nil {
		return "", err
	}
	if len(p.add) > 0 {
		if _, err := git(strings.Join(p.add, "\x00")+"\x00", "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return "", err
		}
	}
	tree, err := git("", "write-tree")
	if err != nil {
		return "", err
	}
	commit := p.head
	if staged != headTree && staged != tree {
		if commit, err = git("", "commit-tree", staged, "-p", commit, "-m", "Rescue: what was staged in the project folder"); err != nil {
			return "", err
		}
	}
	if commit, err = git("", "commit-tree", tree, "-p", commit, "-m", "Rescue: files left in the project folder"); err != nil {
		return "", err
	}
	return commit, verifySaved(p, commit)
}

// verifySaved checks that commit holds every saved file byte for byte, and
// lacks the ones that are deleted on disk.
func verifySaved(p *TidyPlan, commit string) error {
	if len(p.Save) == 0 {
		return nil
	}
	listing, err := runBaseGit(p.Path, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return err
	}
	stored, modes := map[string]string{}, map[string]string{}
	for _, entry := range strings.Split(listing, "\x00") {
		if meta, path, ok := strings.Cut(entry, "\t"); ok {
			if f := strings.Fields(meta); len(f) == 3 && f[1] == "blob" {
				stored[path], modes[path] = f[2], f[0]
			}
		}
	}
	var files []string
	for _, path := range p.Save {
		info, err := os.Lstat(filepath.Join(p.Path, path))
		switch {
		case os.IsNotExist(err):
			if stored[path] != "" {
				return fmt.Errorf("%s was deleted, but the saved copy still has it", path)
			}
		case err != nil:
			return err
		case stored[path] == "":
			return fmt.Errorf("%s could not be saved", path)
		case info.Mode().IsRegular() && info.Mode()&0o100 != 0 && modes[path] != "100755":
			return fmt.Errorf("%s is executable, but git is set not to record that (core.filemode)", path)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(filepath.Join(p.Path, path))
			if err != nil {
				return err
			}
			oid, err := runGitWith(p.Path, gitRun{stdin: target}, "hash-object", "--stdin")
			if err != nil {
				return err
			}
			if oid != stored[path] {
				return fmt.Errorf("the link %s was not saved exactly", path)
			}
		default:
			files = append(files, path)
		}
	}
	for len(files) > 0 {
		batch := files[:min(200, len(files))]
		files = files[len(batch):]
		out, err := runGitWith(p.Path, gitRun{timeout: 5 * time.Minute}, append([]string{"hash-object", "--no-filters", "--"}, batch...)...)
		if err != nil {
			return err
		}
		oids := strings.Fields(out)
		if len(oids) != len(batch) {
			return errors.New("could not check the saved copy")
		}
		for i, path := range batch {
			if oids[i] != stored[path] {
				return fmt.Errorf("%s would not be saved exactly (it changed, or a git filter rewrites it)", path)
			}
		}
	}
	return nil
}

// newRescueBranch makes a new local branch rescue/<folder>-<date>[-n] at
// commit. The folder is in it because session names are shared by all projects.
func newRescueBranch(repo, commit string) (string, error) {
	folder := strings.Trim(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(filepath.Base(repo), "-"), "-")
	folder = strings.Trim(folder[:min(60, len(folder))], "-") // session names hold 100
	base := "rescue/" + folder + "-" + time.Now().Format("2006-01-02")
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		used, err := NameInUse(repo, name)
		if err != nil {
			return "", err
		}
		if used {
			continue
		}
		// The empty old value makes this fail if the branch exists by now.
		if _, err := runBaseGit(repo, "update-ref", "refs/heads/"+name, commit, ""); err != nil {
			return "", err
		}
		return name, nil
	}
	return "", fmt.Errorf("too many %s branches", base)
}

// blockHiddenEdits refuses files git was told not to look at: their edits do
// not show in git status, and a checkout could overwrite them.
func blockHiddenEdits(root string, block func(string, ...any)) error {
	out, err := runBaseGit(root, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 3 {
			continue
		}
		tag, path := entry[0], entry[2:]
		hidden := tag >= 'a' && tag <= 'z' // assume-unchanged
		if tag == 'S' {                    // skip-worktree; normally not on disk
			_, err := os.Lstat(filepath.Join(root, path))
			hidden = err == nil
		}
		if hidden {
			block("git is told to ignore changes to %s (assume-unchanged or skip-worktree)", path)
			return nil
		}
	}
	return nil
}

// replacedByOtherKind reports whether a folder now sits where the tracked file
// path was, or a file where one of its parent folders was. Restoring path
// would then remove whatever is there, ignored files included.
func replacedByOtherKind(root, path string) bool {
	if info, err := os.Lstat(filepath.Join(root, path)); err == nil && info.IsDir() {
		return true
	}
	for dir := filepath.Dir(path); dir != "."; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(root, dir)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func isDevxOwn(path string) bool {
	for _, own := range devxOwnPaths {
		if path == own || (strings.HasSuffix(own, "/") && strings.HasPrefix(path, own)) {
			return true
		}
	}
	return false
}

var (
	secretName = regexp.MustCompile(`(^|[._-])(env|envrc|secrets?|credentials?|netrc|npmrc|pypirc|tfvars|service-account)([._-]|$)|^\.dev\.vars|^id_(rsa|dsa|ecdsa|ed25519)|\.(pem|key|p8|p12|pfx|jks|keystore|mobileprovision)$`)
	sampleName = regexp.MustCompile(`[._-](example|sample|template|dist)$`)
	sourceName = regexp.MustCompile(`\.(go|ts|tsx|mts|cts|js|jsx|mjs|cjs|py|rb|rs|java|kt|swift|c|h|cpp|cs|php|sh|sql|html|css|svelte|vue|md|mdx)$`)
	configName = regexp.MustCompile(`\.local(\.(json|ya?ml|toml|ini|cfg|conf|properties))?$|^(docker-)?compose\.override\.ya?ml$`)
	rootConfig = regexp.MustCompile(`\.(toml|ya?ml|ini|cfg|conf|properties)$`)
	// toolFolders hold one tool's settings and state for this computer.
	toolFolders = []string{".devx/", ".pi/", ".claude/", ".codex/", ".cursor/", ".vscode/", ".idea/"}
)

// looksSecret goes by the file name: environment files, keys, credentials.
func looksSecret(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return secretName.MatchString(name) && !sampleName.MatchString(name) && !sourceName.MatchString(name)
}

// keepInPlace decides whether an untracked path stays in the folder, and why.
// Leaving a file is always safe, so doubtful cases stay.
func keepInPlace(root, path string, bootstrap []string) *TidyKept {
	if strings.HasSuffix(path, "/") {
		// Git lists a folder only when it is a repository of its own. Adding
		// it would record a commit id and none of its files.
		return &TidyKept{Path: path, Reason: "a separate git repository"}
	}
	// A bare repository has no .git, so git lists its files one by one.
	for dir := filepath.Dir(path); dir != "."; dir = filepath.Dir(dir) {
		if isBareRepository(filepath.Join(root, dir)) {
			return &TidyKept{Path: filepath.ToSlash(dir) + "/", Reason: "a separate git repository"}
		}
	}
	ignore := ignoreLine(path)
	if looksSecret(path) {
		return &TidyKept{Path: path, Reason: "looks like environment variables or secrets", Ignore: ignore}
	}
	for _, file := range bootstrap {
		if file = strings.TrimSpace(file); file != "" && filepath.Clean(file) == path {
			return &TidyKept{Path: path, Reason: "DevX copies it into new sessions", Ignore: ignore}
		}
	}
	for _, folder := range toolFolders {
		if strings.HasPrefix(path, folder) {
			if folder == ".devx/" { // may be meant for the repository; name the file
				return &TidyKept{Path: path, Reason: "DevX settings for this project", Ignore: ignore}
			}
			return &TidyKept{Path: folder, Reason: "local tool settings", Ignore: "/" + folder}
		}
	}
	name := strings.ToLower(filepath.Base(path))
	if configName.MatchString(name) || (!strings.Contains(path, "/") && rootConfig.MatchString(name)) {
		return &TidyKept{Path: path, Reason: "a config file", Ignore: ignore}
	}
	info, err := os.Lstat(filepath.Join(root, path))
	switch {
	case err != nil:
		return &TidyKept{Path: path, Reason: "could not be read"}
	case info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular():
		return &TidyKept{Path: path, Reason: "not a regular file"}
	case info.Size() > tidyLargeFile:
		return &TidyKept{Path: path, Reason: fmt.Sprintf("large (%d MB)", info.Size()>>20), Ignore: ignore}
	}
	return nil
}

func isBareRepository(dir string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.IsDir() != (name != "HEAD") {
			return false
		}
	}
	return true
}

// ignoreLine is the .gitignore line that matches exactly path, or "" if one
// line cannot express it.
func ignoreLine(path string) string {
	if strings.ContainsAny(path, "\r\n") || strings.HasSuffix(path, " ") {
		return ""
	}
	return "/" + strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// HideDevxFiles makes git ignore DevX's own files in this clone.
func HideDevxFiles(repo string) error {
	lines := make([]string, len(devxOwnPaths))
	for i, path := range devxOwnPaths {
		lines[i] = "/" + path
	}
	return addExcludes(repo, lines)
}

// addExcludes appends the lines that .git/info/exclude does not have yet.
func addExcludes(repo string, lines []string) error {
	path, err := gitPath(repo, "info/exclude")
	if err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not read %s: %w", path, err)
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(current), "\n") {
		have[strings.TrimRight(line, "\r")] = true
	}
	var add strings.Builder
	for _, line := range lines {
		if !have[line] {
			have[line] = true
			add.WriteString(line + "\n")
		}
	}
	if add.Len() == 0 {
		return nil
	}
	text := "# Added by DevX\n" + add.String()
	if len(current) > 0 && !strings.HasSuffix(string(current), "\n") {
		text = "\n" + text
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// reviewPrompt asks an agent to sort out what a tidy set aside.
func reviewPrompt(p *TidyPlan, branches, ignore []string) string {
	if len(branches) == 0 && len(ignore) == 0 {
		return ""
	}
	var b strings.Builder
	if len(branches) > 0 {
		fmt.Fprintf(&b, "DevX tidied this project's main folder and saved what was lying around in it on local branches that are not pushed: %s. You are on %s.\n\n", strings.Join(branches, ", "), branches[0])
		fmt.Fprintf(&b, "Work out what is worth keeping. Compare each branch with origin/%s, and check whether the changes already landed there or on another branch. Sort them into real work, leftovers that can go (logs, build output, one-off scripts), and unclear.\n\n", p.DefaultBranch)
		fmt.Fprintf(&b, "Then tell me what you found and what you suggest: which changes deserve a pull request, on a fresh branch from origin/%s, and what can be deleted. Do not push anything or delete any branch until I agree. Check for secrets before proposing to push a file.\n", p.DefaultBranch)
	}
	if len(ignore) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("These local config and environment files are in the project's main folder and are not ignored by git. They are not in this worktree. Suggest .gitignore lines for the ones that should never be committed, using general patterns such as .env* where that is better (keep example files tracked), and point out any that look like they belong in the repository. Do not open or print their contents.\n\n")
		b.WriteString(strings.Join(ignore, "\n") + "\n")
	}
	return b.String()
}

// folderUsers names the processes working in root, other than this one and
// the ones that started it. Sessions under .worktrees do not count.
func folderUsers(root string) string {
	out, _ := runCommand(10*time.Second, "lsof", "+c0", "-a", "-d", "cwd", "-FpRcn") // exits 1 for processes it may not read
	type process struct{ parent, name, dir string }
	processes := map[string]*process{}
	var pid string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		value := line[1:]
		if line[0] == 'p' {
			pid = value
			processes[pid] = &process{}
		}
		if cur := processes[pid]; cur != nil {
			switch line[0] {
			case 'R':
				cur.parent = value
			case 'c':
				cur.name = value
			case 'n':
				cur.dir = value
			}
		}
	}
	self := fmt.Sprint(os.Getpid())
	if processes[self] == nil {
		return "could not check which programs are running there"
	}
	for id, hops := self, 0; processes[id] != nil && hops < 100; hops++ {
		parent := processes[id].parent
		delete(processes, id)
		id = parent
	}
	counts := map[string]int{}
	for _, proc := range processes {
		rel, err := filepath.Rel(root, proc.dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || rel == ".worktrees" || strings.HasPrefix(rel, ".worktrees/") {
			continue
		}
		counts[proc.name]++
	}
	var names []string
	for name, n := range counts {
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", name, n)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// gitPath is the absolute path of a file in the repository's git folder.
func gitPath(repo, name string) (string, error) {
	path, err := runBaseGit(repo, "rev-parse", "--git-path", name)
	if err != nil || filepath.IsAbs(path) {
		return path, err
	}
	return filepath.Join(repo, path), nil
}
