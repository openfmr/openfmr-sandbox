#!/bin/sh
# Copies the two programs, as a tar file on standard input, to the sandbox's volume in the current
# Kubernetes namespace. This way no image has to be published.
set -eu
kubectl apply -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: openfmr-sandbox-upload}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  containers:
  - name: upload
    image: alpine:3.22
    command: [sleep, "600"]
    volumeMounts: [{name: program, mountPath: /program}]
    resources: {limits: {cpu: 100m, memory: 64Mi}}
  volumes:
  - name: program
    persistentVolumeClaim: {claimName: openfmr-sandbox-program}
YAML
trap 'kubectl delete pod openfmr-sandbox-upload --now' EXIT
kubectl wait --for=condition=Ready pod/openfmr-sandbox-upload --timeout=120s
kubectl exec -i openfmr-sandbox-upload -- sh -c 'mkdir -p /program/new && tar -xf - -C /program/new && chmod 755 /program/new/* && mv /program/new/* /program/ && sha256sum /program/openfmr /program/sandbox'
