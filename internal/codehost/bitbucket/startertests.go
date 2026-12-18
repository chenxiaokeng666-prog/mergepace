package bitbucket

import "github.com/mergepace/mergepace/internal/codehost"

// StarterTestRunPath is where the starter test run goes.
const StarterTestRunPath = "bitbucket-pipelines.yml"

var _ codehost.StarterTests = (*Adapter)(nil)

// starterTestRun runs the tests of the repository's own kind on every pull
// request. It finds the kind by the files in the repository and stops with a
// plain line when it knows none, so nobody gets a green build that tested
// nothing. It sets the Node version only from a version file that is there. It uses no repository variables and deploys nothing.
const starterTestRun = `# Runs this repository's tests on every pull request. Mergepace added it.
# It picks the way to run them from the files in the repository. If yours
# isn't listed, replace the command in the "Run the tests" step with your own.
image: atlassian/default-image:4
pipelines:
  pull-requests:
    '**':
      - step:
          name: Run the tests
          script:
            - |
              if [ -f go.mod ]; then
                go test ./...
              elif [ -f package.json ]; then
                if [ -f .nvmrc ]; then . "$NVM_DIR/nvm.sh" && nvm install && nvm use; elif [ -f .node-version ]; then . "$NVM_DIR/nvm.sh" && nvm install "$(cat .node-version)" && nvm use "$(cat .node-version)"; fi
                npm ci
                npm test
              elif [ -f Cargo.toml ]; then
                cargo test
              elif [ -f pyproject.toml ] || [ -f requirements.txt ]; then
                python -m pip install pytest
                if [ -f requirements.txt ]; then python -m pip install -r requirements.txt; fi
                python -m pytest
              elif [ -f Makefile ] && grep -q '^test:' Makefile; then
                make test
              else
                echo "No tests found to run. Edit bitbucket-pipelines.yml and put your test command in the 'Run the tests' step."
                exit 1
              fi
`

// StarterTestRun is a Bitbucket Pipelines file that runs the repository's
// tests on pull requests.
func (*Adapter) StarterTestRun() (string, string, bool) {
	return StarterTestRunPath, starterTestRun, true
}
