// Package cli updates rancher references in the cli repo
package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/go-github/v93/github"
	ecmExec "github.com/rancher/ecm-distro-tools/exec"
	"github.com/rancher/ecm-distro-tools/repository"
	"golang.org/x/mod/semver"
)

// CreateTag creates a tag (not a GitHub release) on the head of branch, or on sha if given.
// For pre-releases the tag suffix is computed from the latest existing one, e.g. v1.0.0 -> v1.0.0-rc.1.
func CreateTag(ctx context.Context, ghClient *github.Client, owner, repo, baseTag, sha, branch, releaseType string, preRelease, dryRun bool) (string, string, error) {
	if !semver.IsValid(baseTag) {
		return "", "", errors.New("the base tag is invalid: " + baseTag)
	}

	if sha == "" {
		latestCommit, err := repository.BranchLatestCommitSHA(ctx, ghClient, owner, repo, branch)
		if err != nil {
			return "", "", err
		}
		sha = latestCommit
	}

	tag := baseTag
	if preRelease {
		// the trailing dot gives the cli format v1.0.0-rc.1
		preReleaseTag, err := repository.LatestPreReleaseTag(ctx, ghClient, owner, repo, releaseType+".", baseTag)
		if err != nil {
			return "", "", err
		}
		tag = preReleaseTag
	}

	if dryRun {
		fmt.Println("dry run, skipping creating tag")
		return tag, sha, nil
	}
	return repository.CreateTag(ctx, ghClient, owner, repo, tag, sha)
}

func ReleaseBranchFromTag(tag string) (string, error) {
	majorMinor := semver.MajorMinor(tag)

	if majorMinor == "" {
		return "", errors.New("the tag isn't a valid semver: " + tag)
	}

	return majorMinor, nil
}

// UpdateRancherReferences bumps the rancher/rancher go modules in the cli repo to rancherCommitSHA.
// If rancherCommitSHA is empty, the latest commit of rancherReleaseBranch is used.
func UpdateRancherReferences(ctx context.Context, ghClient *github.Client, tag, rancherRepoName, rancherRepoOwner, rancherCommitSHA, rancherReleaseBranch, cliUpstreamURL, cliReleaseBranch, cliRepoName, githubUsername string, dryRun bool) error {
	commitSHA := rancherCommitSHA
	if commitSHA == "" {
		var err error
		commitSHA, err = repository.BranchLatestCommitSHA(ctx, ghClient, rancherRepoOwner, rancherRepoName, rancherReleaseBranch)
		if err != nil {
			return fmt.Errorf("failed to get latest commit of rancher branch %s: %v", rancherReleaseBranch, err)
		}
	}

	if err := updateRancherReferencesAndPush(tag, cliReleaseBranch, commitSHA, cliUpstreamURL, dryRun); err != nil {
		return err
	}

	return createCLIReferencesPR(ctx, ghClient, tag, commitSHA, cliReleaseBranch, cliRepoName, rancherRepoOwner, githubUsername)
}

func UpdateCLIRefsBranchName(tag string) string {
	return "update-cli-build-refs-" + tag
}

func updateRancherReferencesAndPush(tag, releaseBranch, rancherCommitSHA, cliUpstreamURL string, dryRun bool) error {
	updateScriptVars := map[string]string{
		"Tag":              tag,
		"ReleaseBranch":    releaseBranch,
		"RancherCommitSHA": rancherCommitSHA,
		"DryRun":           strconv.FormatBool(dryRun),
		"BranchName":       UpdateCLIRefsBranchName(tag),
		"CLIUpstreamURL":   cliUpstreamURL,
	}

	fmt.Println("creating update cli references script template")
	updateScriptOut, err := ecmExec.RunTemplatedScript("./", "replace_cli_ref.sh", updateRancherReferencesScript, nil, updateScriptVars)
	if err != nil {
		fmt.Println("error executing script")
		return err
	}
	fmt.Println(updateScriptOut)
	return nil
}

func createCLIReferencesPR(ctx context.Context, ghClient *github.Client, tag, rancherCommitSHA, releaseBranch, cliRepoName, rancherRepoOwner, githubUsername string) error {
	pull := github.CreatePullRequest{
		Title:               new("Bump Rancher version to " + tag),
		Base:                releaseBranch,
		Head:                githubUsername + ":" + UpdateCLIRefsBranchName(tag),
		Body:                new("```" + tag + ": " + rancherCommitSHA + "```"),
		MaintainerCanModify: new(true),
	}

	// creating a pr from your fork branch
	pr, _, err := ghClient.PullRequests.Create(ctx, rancherRepoOwner, cliRepoName, pull)
	if err != nil {
		return err
	}

	fmt.Println("Pull Request created successfully:", pr.GetHTMLURL())

	return nil
}

const updateRancherReferencesScript = `#!/bin/sh
set -ex
OS=$(uname -s)
# Set variables (these are populated by Go's template engine)
DRY_RUN="{{ .DryRun }}"
TAG="{{ .Tag }}"
BRANCH_NAME="{{ .BranchName }}"
RELEASE_BRANCH="{{ .ReleaseBranch }}"
RANCHER_COMMIT_SHA="{{ .RancherCommitSHA }}"
UPSTREAM_URL="{{ .CLIUpstreamURL }}"

# Add upstream remote if it doesn't exist
# Note: Using ls | grep is not recommended for general use, but it's okay here
# since we're only checking for 'rancher'
git remote -v | grep -w upstream || git remote add upstream "$UPSTREAM_URL"
git fetch upstream
git stash

# Delete the branch if it exists, then create a new one based on upstream
git branch -D "${BRANCH_NAME}" > /dev/null 2>&1 || true
git checkout -B "${BRANCH_NAME}" "upstream/$RELEASE_BRANCH"
# git clean -xfd

# Function to update the file
update_go_mod() {
	echo "Updating pkg/apis module..."
	go get "github.com/rancher/rancher/pkg/apis@$RANCHER_COMMIT_SHA"
	sleep 2

	echo "Updating pkg/client module..."
	go get "github.com/rancher/rancher/pkg/client@$RANCHER_COMMIT_SHA"

	sleep 2
	go mod tidy
}

# Run the update function
update_go_mod

git add go.mod go.sum

# Cleaning temp files/scripts
git clean -f

git commit --signoff -m "Update Rancher refs to ${TAG}"

# Push the changes if not a dry run
if [ "${DRY_RUN}" = false ]; then
	git push --set-upstream origin "${BRANCH_NAME}" # run git remote -v for your origin
fi`
