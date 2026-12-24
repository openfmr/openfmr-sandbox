# OpenFMR sandbox

The public playground for [OpenFMR](https://github.com/openfmr/openfmr), an open-source FHIR server: **[sandbox.openfmr.org](https://sandbox.openfmr.org)**

Every visitor gets a space of their own with a few sample patients, a page to send requests from, and a token for use with any FHIR client. No sign-up. **It is for made-up data only.**

```sh
curl -X POST https://sandbox.openfmr.org/sandbox/spaces
```

The answer has the FHIR address, the token, and the time the space ends.

## How it works

This program runs in front of an ordinary OpenFMR server. A space is a tenant, and its token opens only that tenant.

- A space is deleted after 24 hours. All of them are deleted when this program starts, because it makes a new signing key.
- Limits: 100 spaces at a time, and for each space 3,000 requests, 300 saves and 64 kB in one request. They are in `sandbox.go`.
- When its public address starts with `https://`, a visitor who comes over plain `http://` is sent to it, and other unencrypted requests are refused. The gateway in front must set `X-Forwarded-Proto`, as Traefik does.
- It needs a database of its own, and refuses to start if it finds any other tenant there.

**What is kept:** before a space is deleted, its audit records are counted by action and record type. The counts stay in the table `sandbox_use`, and the times of each space in `sandbox_space`. Nothing a visitor typed is kept.

## Develop

`./test.sh` runs the tests with the real OpenFMR server and a temporary PostgreSQL. You need Go 1.26 or newer, and Docker.

To use a newer OpenFMR: `go get -tool github.com/openfmr/openfmr/cmd/openfmr@main && go mod tidy`

## Put it online

It needs a Kubernetes namespace with Traefik and cert-manager, and a DNS `A` record for the address. In `deploy/`:

1. `./build.sh`
2. The first time only: `./secrets.sh`
3. `kubectl apply -f sandbox.yaml`
4. `tar -C ../out -cf - openfmr sandbox | ./upload.sh`. The first start waits for this.
5. If the namespace blocks incoming traffic, the site answers "Bad Gateway". A cluster administrator must then run `kubectl apply -n NAMESPACE -f network-policy.yaml`.

For an update, repeat steps 1, 3 and 4, then `kubectl rollout restart deployment/openfmr-sandbox`.

To see how much it is used:

```sh
kubectl exec deploy/openfmr-sandbox -c postgres -- psql -U postgres openfmr -c \
  "SELECT date(created_at), count(DISTINCT slug) AS spaces, sum(requests) AS requests
   FROM sandbox_space LEFT JOIN sandbox_use USING (slug) GROUP BY 1 ORDER BY 1"
```

To remove everything, with the record of use: `kubectl delete -f sandbox.yaml` and `kubectl delete secret openfmr-sandbox openfmr-sandbox-migrate openfmr-sandbox-server`.
