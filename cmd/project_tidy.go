package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jfox85/devx/config"
	"github.com/jfox85/devx/session"
	"github.com/spf13/cobra"
)

var (
	tidyDryRun bool
	tidyYes    bool
	tidyForce  bool
	tidyIgnore bool
)

var projectTidyCmd = &cobra.Command{
	Use:   "tidy [alias]",
	Short: "Clean up a project's main folder without losing anything",
	Long: `Save whatever is lying around in a project's main folder on a local
rescue/<folder>-<date> branch, then put the folder on the latest default branch.

It shows what it would do and asks first. Files git does not track stay where
they are if they look like environment files, keys or config, are very large, or
belong to a nested repository. Edits to tracked files are always moved to the
rescue branch, except that it refuses when a tracked secrets file has changes.
Nothing is pushed.
Without an alias it tidies the project of the current directory.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runProjectTidy,
}

func init() {
	projectCmd.AddCommand(projectTidyCmd)
	projectTidyCmd.Flags().BoolVar(&tidyDryRun, "dry-run", false, "Only show what would happen")
	projectTidyCmd.Flags().BoolVarP(&tidyYes, "yes", "y", false, "Do not ask for confirmation")
	projectTidyCmd.Flags().BoolVar(&tidyForce, "force", false, "Go ahead although a program is running in the folder")
	projectTidyCmd.Flags().BoolVar(&tidyIgnore, "ignore", false, "Hide the local config files that stay from git (.git/info/exclude)")
}

func runProjectTidy(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true // a refusal is about the folder, not the command line
	registry, err := config.LoadProjectRegistry()
	if err != nil {
		return fmt.Errorf("failed to load project registry: %w", err)
	}
	var alias string
	var project *config.Project
	if len(args) == 1 {
		alias = args[0]
		if project, err = registry.GetProject(alias); err != nil {
			return err
		}
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if alias, project = registry.FindProjectForDir(cwd); project == nil {
			return fmt.Errorf("no registered project here; give its alias")
		}
	}
	if project.NoWorktree {
		return fmt.Errorf("sessions of project '%s' run in its folder, so it is never tidied", alias)
	}
	bootstrap, err := config.ProjectBootstrapFiles(project.Path)
	if err != nil {
		return err
	}
	if err := session.RefreshOrigin(project.Path, project.DefaultBranch, 30*time.Second); err != nil {
		fmt.Printf("Warning: could not fetch from origin, using the last fetched version: %v\n", err)
	}
	plan, err := session.PlanTidy(project.Path, project.DefaultBranch, bootstrap)
	if err != nil {
		return err
	}
	printTidyPlan(plan)
	if plan.Blocked != "" {
		return fmt.Errorf("cannot tidy this folder: %s", plan.Blocked)
	}
	if tidyDryRun || (!plan.Needed() && (!tidyIgnore || len(plan.IgnoreLines()) == 0)) {
		return nil
	}
	if plan.InUse != "" && !tidyForce {
		return fmt.Errorf("the folder is in use: %s. Stop that first, or use --force", plan.InUse)
	}
	if !tidyYes {
		fmt.Print("\nTidy this folder? (y/N): ")
		answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
			fmt.Println("Nothing was changed.")
			return nil
		}
	}
	res, err := session.Tidy(project.Path, project.DefaultBranch, bootstrap, session.TidyOptions{Token: plan.Token, InUseOK: tidyForce, IgnoreKept: tidyIgnore})
	if err != nil {
		return err
	}
	for _, warning := range res.Warnings {
		fmt.Printf("Warning: %s\n", warning)
	}
	fmt.Printf("%s is on origin/%s.\n", plan.Path, plan.DefaultBranch)
	for _, branch := range res.Branches {
		fmt.Printf("Saved on local branch %s. To look through it: devx session create %s --project %s\n", branch, branch, alias)
	}
	return nil
}

func printTidyPlan(p *session.TidyPlan) {
	fmt.Println(p.Path)
	if !p.Needed() {
		fmt.Println("Nothing to tidy.")
	}
	if p.Branch != p.DefaultBranch {
		from := p.Branch
		if from == "" {
			from = "a detached commit"
		}
		fmt.Printf("Switches from %s to %s.\n", from, p.DefaultBranch)
	}
	if p.Branch == p.DefaultBranch && p.Behind > 0 {
		fmt.Printf("Updates %s by %d commit(s).\n", p.Branch, p.Behind)
	}
	if p.Unpushed > 0 {
		fmt.Printf("Moves %d unpushed commit(s) on %s to a rescue branch.\n", p.Unpushed, p.DefaultBranch)
	}
	if len(p.Save) > 0 {
		fmt.Printf("\nMoves to a rescue branch (%d):\n", len(p.Save))
		for i, path := range p.Save {
			if i == 40 {
				fmt.Printf("  ... and %d more\n", len(p.Save)-i)
				break
			}
			fmt.Printf("  %q\n", path)
		}
	}
	if len(p.Kept) > 0 {
		fmt.Printf("\nStays in the folder (%d):\n", len(p.Kept))
		for _, k := range p.Kept {
			fmt.Printf("  %q: %s\n", k.Path, k.Reason)
		}
	}
	if lines := p.IgnoreLines(); len(lines) > 0 {
		fmt.Printf("\nSuggested for .gitignore (--ignore hides them in this clone only):\n  %s\n", strings.Join(lines, "\n  "))
	}
}
