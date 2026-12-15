#!/bin/sh
set -eu
work=$(mktemp -d)
trap 'rm -rf "$work" /tmp/infraweave-ansible-contract.txt' EXIT
records=${INFRAWEAVE_ANSIBLE_RECORD_DIR:-$work}
mkdir -p "$records"
export ANSIBLE_CALLBACKS_ENABLED=infraweave
ansible-playbook --version
expected=${RUNNER_TOOL_VERSION:-$(jq -r '.tools.ansible.version' /opt/image-tests/versions.json)}
[ "$(ansible-playbook --version | sed -n '1s/^ansible-playbook \[core \(.*\)\]$/\1/p')" = "$expected" ]
for phase in check apply fail; do
 export INFRAWEAVE_ANSIBLE_RECORD="$records/$phase.jsonl"
 args=
 case "$phase" in check) args=--check ;; fail) args='-e terminal_failure=true' ;; esac
 code=0
 # args are the fixed flags above, never user-supplied shell text.
 ansible-playbook /opt/image-tests/tests/ansible.yml $args > "$work/$phase.log" 2>&1 || code=$?
 cat "$work/$phase.log"
 if [ "$phase" = fail ]; then [ "$code" -eq 2 ]; else [ "$code" -eq 0 ]; fi
 if [ "$phase" = check ]; then
  [ ! -e /tmp/infraweave-ansible-contract.txt ]
 else
  [ "$(cat /tmp/infraweave-ansible-contract.txt)" = sentinel-private-module-value-84931 ]
 fi
 if grep -q 'sentinel-private-' "$work/$phase.log" "$INFRAWEAVE_ANSIBLE_RECORD"; then
  echo 'Ansible leaked no_log content' >&2; exit 1
 fi
done
echo 'Ansible compatibility: check, apply, failure and no_log passed; the record is checked by the caller'
