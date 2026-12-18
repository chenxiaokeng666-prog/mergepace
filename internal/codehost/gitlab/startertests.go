package gitlab

import "github.com/mergepace/mergepace/internal/codehost"

// This file is GitLab's starter test run (codehost.StarterTests): the
// file Setup offers to add to a repository whose merge requests run no
// tests. It is only text: nothing here reads or writes GitLab.

var _ codehost.StarterTests = (*Adapter)(nil)

// StarterTestRunPath is where the starter test run goes.
const StarterTestRunPath = ".gitlab-ci.yml"

// starterTestRun runs the tests of the repository's own kind on merge
// request pipelines only. It finds the kind by the files in the
// repository and stops with a plain line when it knows none, so nobody
// gets a green check that tested nothing. It uses one plain image and
// installs only the tools the kind needs; the Go toolchain follows
// go.mod, and the Node and Python versions follow their version files
// when those are present. It needs no runner tags and no CI/CD variables.
const starterTestRun = `# Runs this repository's tests on every merge request. Mergepace added it.
# It picks the way to run them from the files in the repository. If yours
# isn't listed, replace the "Run the tests" lines with your own command.
tests:
  image: ubuntu:24.04
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  script:
    - export DEBIAN_FRONTEND=noninteractive
    - |
      if [ -f go.mod ]; then
        apt-get update -qq && apt-get install -y -qq golang-go ca-certificates git
        go test ./...
      elif [ -f package.json ]; then
        apt-get update -qq && apt-get install -y -qq nodejs npm ca-certificates git
        if [ -f .nvmrc ]; then NODE_VERSION_FILE=.nvmrc; elif [ -f .node-version ]; then NODE_VERSION_FILE=.node-version; fi
        if [ -n "$NODE_VERSION_FILE" ]; then npm install -g n && n "$(cat "$NODE_VERSION_FILE")"; fi
        npm ci
        npm test
      elif [ -f Cargo.toml ]; then
        apt-get update -qq && apt-get install -y -qq cargo gcc ca-certificates git
        cargo test
      elif [ -f pyproject.toml ] || [ -f requirements.txt ]; then
        apt-get update -qq && apt-get install -y -qq python3 python3-pip python3-venv ca-certificates git
        python3 -m venv /tmp/venv
        if [ -f .python-version ]; then
          /tmp/venv/bin/pip install -q uv
          /tmp/venv/bin/uv venv --python "$(cat .python-version)" /tmp/venv-tests
          . /tmp/venv-tests/bin/activate
        else
          . /tmp/venv/bin/activate
        fi
        python -m pip install pytest
        if [ -f requirements.txt ]; then python -m pip install -r requirements.txt; fi
        python -m pytest
      elif [ -f Makefile ] && grep -q '^test:' Makefile; then
        apt-get update -qq && apt-get install -y -qq make ca-certificates git
        make test
      else
        echo "No tests found to run. Edit .gitlab-ci.yml and put your test command in the 'tests' job."
        exit 1
      fi
`

// StarterTestRun is a GitLab CI file that runs the repository's tests on
// merge request pipelines.
func (*Adapter) StarterTestRun() (string, string, bool) {
	return StarterTestRunPath, starterTestRun, true
}
