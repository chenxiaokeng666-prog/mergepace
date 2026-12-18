package azuredevops

import "github.com/mergepace/mergepace/internal/codehost"

var _ codehost.StarterTests = (*Adapter)(nil)

// StarterTestRunPath is where the starter test run goes.
const StarterTestRunPath = "azure-pipelines.yml"

// starterTestRun runs the tests of the repository's own kind on every pull
// request. It finds the kind by the files in the repository and stops with
// a plain line when it knows none, so nobody gets a green check that
// tested nothing. It uses the Go or Node version the repository asks for,
// each only when its version file is there. It uses no secrets.
const starterTestRun = `# Runs this repository's tests on every pull request. Mergepace added it.
# On Azure Repos, a pull request runs this file only after a build validation
# branch policy points at this pipeline (Azure Repos ignores the "pr:" lines
# below). Add one under Project settings > Repositories > Policies.
# It picks the way to run the tests from the files in the repository. If
# yours isn't listed, replace the "Run the tests" step with your own command.
trigger: none
pr:
  branches:
    include: ['*']
pool:
  vmImage: ubuntu-latest
steps:
  - checkout: self
  - script: |
      set -e
      # Use the Node version the repository asks for, when it names one.
      nodeversion=""
      if [ -f .nvmrc ]; then nodeversion=$(tr -d 'v \r\n' < .nvmrc)
      elif [ -f .node-version ]; then nodeversion=$(tr -d 'v \r\n' < .node-version); fi
      if [ -n "$nodeversion" ] && [ -f package.json ]; then
        npm install --no-save --prefix "$HOME/.node-for-tests" "node@$nodeversion"
        export PATH="$HOME/.node-for-tests/node_modules/.bin:$PATH"
      fi
      if [ -f go.mod ]; then
        # Go fetches the version go.mod asks for by itself.
        GOTOOLCHAIN=auto go test ./...
      elif [ -f package.json ]; then
        npm ci
        npm test
      elif [ -f Cargo.toml ]; then
        cargo test
      elif [ -f pyproject.toml ] || [ -f requirements.txt ]; then
        python3 -m pip install pytest
        if [ -f requirements.txt ]; then python3 -m pip install -r requirements.txt; fi
        python3 -m pytest
      elif [ -f Makefile ] && grep -q '^test:' Makefile; then
        make test
      else
        echo "No tests found to run. Edit azure-pipelines.yml and put your test command in the 'Run the tests' step."
        exit 1
      fi
    displayName: Run the tests
`

// StarterTestRun is an Azure Pipelines file that runs the repository's
// tests on pull requests.
func (*Adapter) StarterTestRun() (string, string, bool) {
	return StarterTestRunPath, starterTestRun, true
}
