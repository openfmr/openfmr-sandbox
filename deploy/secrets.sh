#!/bin/sh
# Creates the sandbox's passwords in the current Kubernetes namespace. Run it once, before
# sandbox.yaml. PostgreSQL keeps the first passwords, so it refuses to replace them.
set -eu
if kubectl get secret openfmr-sandbox >/dev/null 2>&1; then
	echo "the passwords exist already" >&2
	exit 1
fi
new() { head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
admin=$(new) owner=$(new) app=$(new) host=127.0.0.1:5432
kubectl create -f - <<YAML
apiVersion: v1
kind: Secret
metadata: {name: openfmr-sandbox}
stringData: {admin-password: "$admin"}
---
apiVersion: v1
kind: Secret
metadata: {name: openfmr-sandbox-migrate}
stringData:
  OPENFMR_ADMIN_DATABASE_URL: postgres://postgres:$admin@$host/postgres
---
apiVersion: v1
kind: Secret
metadata: {name: openfmr-sandbox-server}
stringData:
  OPENFMR_OWNER_DATABASE_URL: postgres://openfmr_owner:$owner@$host/openfmr
  OPENFMR_DATABASE_URL: postgres://openfmr_app:$app@$host/openfmr
YAML
