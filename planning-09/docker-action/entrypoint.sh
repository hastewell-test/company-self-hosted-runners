#!/bin/sh
echo "RESULT job=$GITHUB_JOB tag=docker-action user=$(id -u) pwd=$(pwd) GITHUB_WORKSPACE=$GITHUB_WORKSPACE content=[$(ls -A | tr '\n' ' ')]"
touch "m-$GITHUB_JOB-docker" && echo "RESULT job=$GITHUB_JOB tag=docker-action wrote m-$GITHUB_JOB-docker"
