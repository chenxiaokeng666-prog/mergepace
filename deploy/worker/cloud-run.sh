#!/usr/bin/env bash
# Runs the Mergepace worker on Google Cloud Run (docs/worker-container.md,
# "Run it on Cloud Run"), from a worker container set up on this machine:
#
# 1. Start the worker container here with the line from Mergepace's Team
#    tab, and press Approve.
# 2. With gcloud signed in to your Google Cloud project:
#
#      docker exec mergepace-worker cat /usr/local/share/mergepace/cloud-run.sh > cloud-run.sh
#      bash cloud-run.sh
#
# It saves the container's keys and your agent's API key in Secret Manager
# (asking for the key once, hidden), runs the same image as a Cloud Run
# worker pool with one instance (its CPU is always on: the worker waits for
# work), and removes the container here, so the same keys never run twice.
# Safe to run again, e.g. with a new container's keys after they expire: it
# adds new secret versions and deploys again.
#
# Optional settings, as environment variables:
#   PROJECT=<id>     default: gcloud's project
#   REGION=us-central1   CPU=2   MEMORY=4Gi
#   NAME=mergepace-worker        the worker pool, its secrets and account
#   CONTAINER=mergepace-worker   the set-up container on this machine
#   IMAGE=<image>    default: the container's image. Cloud Run pulls only
#                    from Artifact Registry (or Container Registry) and
#                    Docker Hub; for an image elsewhere, the script stops
#                    first and gives the lines that copy it there.
#   The agent's key variable (`mergepace work --print` names it): the API
#   key, so it isn't asked.
set -euo pipefail
# Never wait on a question: some prompts go to the hidden error output.
export CLOUDSDK_CORE_DISABLE_PROMPTS=1

say() { echo "$*" >&2; }
stop() {
	echo "Stopped: $*" >&2
	exit 1
}

CONTAINER=${CONTAINER:-mergepace-worker}
NAME=${NAME:-mergepace-worker}
REGION=${REGION:-us-central1}
CPU=${CPU:-2}
MEMORY=${MEMORY:-4Gi}
# The keys' folder in the image is open only to the worker (Dockerfile), so
# the agent users can't reach the file mounted in it.
KEYS_FILE=/etc/mergepace-worker/keys/keys.json
KEYS_SECRET=$NAME-keys
AGENT_SECRET=$NAME-agent-key

command -v docker >/dev/null || stop "there's no docker here: run this on the machine where the worker container is set up."
command -v gcloud >/dev/null || stop "there's no gcloud here: install the Google Cloud CLI (cloud.google.com/sdk) and run gcloud auth login, then run this again."
PROJECT=${PROJECT:-$(gcloud config get-value project 2>/dev/null || :)}
[ -n "$PROJECT" ] || stop "no Google Cloud project is set: run gcloud config set project <your project>, then run this again."
# Worker pools are in gcloud's beta commands until there's a GA one; with
# prompts off, gcloud would stop at the deploy instead of offering them.
if gcloud run worker-pools --help >/dev/null 2>&1; then
	pools=(gcloud run worker-pools)
elif gcloud beta run worker-pools --help >/dev/null 2>&1; then
	pools=(gcloud beta run worker-pools)
else
	stop "this gcloud has no Cloud Run worker pools: run gcloud components install beta (or, if gcloud came with your system's packages, update them), then run this again."
fi

info=$(docker exec "$CONTAINER" mergepace work --print --json 2>/dev/null) ||
	stop "there's no worker container $CONTAINER here: start it with the line from Mergepace's Team tab, press Approve, then run this again."
# field reads one value of the worker's answer with the container's jq, so
# this machine needs none.
field() { printf '%s' "$info" | docker exec -i "$CONTAINER" jq -r "$1"; }
[ "$(field '.keys_work')" = true ] ||
	stop "the container $CONTAINER has no working keys yet: press Approve on Mergepace's Team tab (or start it with a new line from there), then run this again."
key_env=$(field '.key_env // ""')
[ -n "$key_env" ] ||
	stop "the worker's agent takes no API key, and on Cloud Run nobody can sign it in: pick an agent that does, or keep the container on your own machine."
[[ $key_env =~ ^[A-Z_][A-Z0-9_]*$ ]] || stop "the agent's key variable $key_env isn't a plain name."
image=${IMAGE:-$(docker inspect -f '{{.Config.Image}}' "$CONTAINER")}

# Cloud Run pulls only from Artifact Registry (or Container Registry) and
# Docker Hub: check before anything is saved, not at the deploy.
host=${image%%/*}
if [ "$host" = "$image" ] || [[ ! $host =~ [.:] && $host != localhost ]]; then
	host=docker.io # no registry named: Docker Hub
fi
case $host in
*-docker.pkg.dev | gcr.io | *.gcr.io | docker.io | index.docker.io | registry-1.docker.io) ;;
*)
	ar=$REGION-docker.pkg.dev/$PROJECT/mergepace/mergepace-worker:latest
	stop "Cloud Run can't pull $image: it pulls only from Artifact Registry and Docker Hub. Copy the image to Artifact Registry in $PROJECT, then run this again with it:

  gcloud artifacts repositories create mergepace --repository-format=docker --location $REGION --project $PROJECT
  gcloud auth configure-docker $REGION-docker.pkg.dev
  docker tag $image $ar
  docker push $ar
  IMAGE=$ar bash cloud-run.sh"
	;;
esac

say "Turning on Cloud Run and Secret Manager in $PROJECT..."
gcloud services enable run.googleapis.com secretmanager.googleapis.com --project "$PROJECT" >/dev/null

# put_secret NAME: what comes in becomes the secret's newest version. It
# never goes on a command line.
put_secret() {
	if gcloud secrets describe "$1" --project "$PROJECT" >/dev/null 2>&1; then
		gcloud secrets versions add "$1" --data-file=- --project "$PROJECT" >/dev/null
	else
		gcloud secrets create "$1" --data-file=- --replication-policy=automatic --project "$PROJECT" >/dev/null
	fi
}

say "Saving the worker's keys in the secret $KEYS_SECRET..."
docker exec "$CONTAINER" mergepace-entrypoint --print-keys | put_secret "$KEYS_SECRET"

if [ -n "${!key_env:-}" ]; then
	say "Saving the API key from $key_env in the secret $AGENT_SECRET..."
	printf '%s' "${!key_env}" | put_secret "$AGENT_SECRET"
elif ! gcloud secrets describe "$AGENT_SECRET" --project "$PROJECT" >/dev/null 2>&1; then
	[ -t 0 ] || stop "set $key_env to your agent's API key, then run this again."
	read -rsp "Your agent's API key ($key_env; it isn't shown): " key
	echo >&2
	[ -n "$key" ] || stop "no API key was given: run this again and paste it."
	say "Saving it in the secret $AGENT_SECRET..."
	printf '%s' "$key" | put_secret "$AGENT_SECRET"
	unset key
fi

# The worker's own account, which may read only its two secrets.
account=$NAME@$PROJECT.iam.gserviceaccount.com
if ! gcloud iam service-accounts describe "$account" --project "$PROJECT" >/dev/null 2>&1; then
	gcloud iam service-accounts create "$NAME" --display-name "Mergepace worker" --project "$PROJECT" >/dev/null
fi
# A new account takes a few seconds to reach IAM, so its first bindings may
# be refused: try again a few times.
for s in "$KEYS_SECRET" "$AGENT_SECRET"; do
	for try in 1 2 3 4 5 6; do
		gcloud secrets add-iam-policy-binding "$s" --member "serviceAccount:$account" \
			--role roles/secretmanager.secretAccessor --project "$PROJECT" >/dev/null && break
		[ "$try" -lt 6 ] || stop "Google Cloud refused to let the account $account read the secret $s: run this again in a minute."
		say "The new account isn't ready yet; trying again in 5 seconds..."
		sleep 5
	done
done

say "Starting $image on Cloud Run as the worker pool $NAME ($CPU CPU, $MEMORY, one instance)..."
"${pools[@]}" deploy "$NAME" --project "$PROJECT" --region "$REGION" \
	--image "$image" --service-account "$account" --scaling 1 --cpu "$CPU" --memory "$MEMORY" \
	--set-secrets "$KEYS_FILE=$KEYS_SECRET:latest,$key_env=$AGENT_SECRET:latest" \
	--set-env-vars "MERGEPACE_KEYS_FILE=$KEYS_FILE"

docker rm -f "$CONTAINER" >/dev/null
say "Done: the worker runs on Cloud Run as $NAME. Its lines are in the Google Cloud console: Cloud Run, Worker pools, $NAME, Logs."
say "The container here is removed, so the same keys never run twice (its volume still has them: docker volume rm mergepace-worker removes it)."
