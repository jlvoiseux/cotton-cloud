# Security

Cotton Cloud is a development tool for one machine. It is built on these
assumptions, and is not safe to run outside them:

- Every port it opens (the AWS API, S3, the registry, the console, Grafana, DNS,
  admission webhooks, the autoscaler's gRPC, the Kubernetes APIs and the ports node
  groups publish) listens on `127.0.0.1` only. Do not forward or proxy them to a
  network: there is no authentication, any credentials are accepted, and IAM is not
  enforced.
- The console and the API refuse cross-site writes and foreign `Host` headers, so a web
  page you visit cannot drive them.
- Database passwords, SSM parameters and Tofu state are stored in plain text in the
  state directory (`~/.cotton` by default) and in Docker volumes. Use test credentials,
  never production secrets.
- A shell where `cotton env` was not evaluated talks to real AWS with your real
  credentials. Check `echo $AWS_ENDPOINT_URL` before applying.

## Reporting a vulnerability

Please report security issues privately through GitHub's "Report a vulnerability"
(Security tab of the repository) rather than in a public issue.
