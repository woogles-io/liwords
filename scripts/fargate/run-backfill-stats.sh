#!/usr/bin/env bash
# Starts cmd/backfill-stats as a one-off Fargate task, with the image the
# liwords-api service is running. It registers a revision of
# liwords-backfill-stats: the API's task definition (settings, secrets, role,
# word lists on EFS, logs) without its health check and port, with this
# command, and bigger. It doesn't wait: a full run takes hours.
#
#   scripts/fargate/run-backfill-stats.sh -every 100 -dry-run  # measure, write nothing
#   scripts/fargate/run-backfill-stats.sh -every 100           # a 1% sample
#   scripts/fargate/run-backfill-stats.sh                      # every game
#   scripts/fargate/run-backfill-stats.sh -from-id 4100000     # resume
#
# Arguments go to backfill-stats (see its -h). CPU and MEMORY size the task
# (default 2048 and 4096). Run it outside the database backup's window
# (18:00-22:00 UTC). If it is stopped, resume from the last "through" it
# logged.
set -euo pipefail

CPU=${CPU:-2048}
MEMORY=${MEMORY:-4096}
# BINARY picks another one-off command in the image, e.g.
#   BINARY=fix-ended-at scripts/fargate/run-backfill-stats.sh -apply
BINARY=${BINARY:-backfill-stats}
FAMILY=liwords-$BINARY

base_output() {
  aws cloudformation describe-stacks --stack-name liwords-base \
    --query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue" --output text
}
cluster=$(base_output ClusterName)
network="awsvpcConfiguration={subnets=[$(base_output Subnets)],securityGroups=[$(base_output TaskSecurityGroupId)],assignPublicIp=ENABLED}"
api_def=$(aws ecs describe-services --cluster "$cluster" --services liwords-api \
  --query 'services[0].taskDefinition' --output text)

def=$(aws ecs describe-task-definition --task-definition "$api_def" --query taskDefinition |
  jq --arg family "$FAMILY" --arg binary "$BINARY" --arg cpu "$CPU" --arg memory "$MEMORY" --args '
    .family = $family | .cpu = $cpu | .memory = $memory
    | .containerDefinitions[0] |= (
        .command = (["/opt/\($binary)"] + $ARGS.positional)
        | del(.healthCheck, .portMappings)
        | .environment = ([.environment[] | select(.name != "GOMEMLIMIT")]
            + [{name: "GOMEMLIMIT", value: "\(($memory | tonumber) * 8 / 10 | floor)MiB"}]))
    | del(.taskDefinitionArn, .revision, .status, .requiresAttributes, .compatibilities,
          .registeredAt, .registeredBy)' -- "$@")
def_arn=$(aws ecs register-task-definition --cli-input-json "$def" \
  --query taskDefinition.taskDefinitionArn --output text)
image=$(jq -r '.containerDefinitions[0].image' <<<"$def")
echo "Running $BINARY $* ($image, ${CPU} CPU, ${MEMORY} MiB) on $cluster"

task=$(aws ecs run-task --cluster "$cluster" --task-definition "$def_arn" --launch-type FARGATE \
  --network-configuration "$network" --started-by "$BINARY" \
  --query 'tasks[0].taskArn' --output text)
if [[ -z "$task" || "$task" == None ]]; then
  echo "the task didn't start" >&2
  exit 1
fi
id=${task##*/}
container=$(jq -r '.containerDefinitions[0].name' <<<"$def")
prefix=$(jq -r '.containerDefinitions[0].logConfiguration.options["awslogs-stream-prefix"]' <<<"$def")
group=$(jq -r '.containerDefinitions[0].logConfiguration.options["awslogs-group"]' <<<"$def")
echo "Task $id started. Follow it:"
echo "  aws logs tail $group --log-stream-names $prefix/$container/$id --follow"
echo "Stop it:"
echo "  aws ecs stop-task --cluster $cluster --task $id"
