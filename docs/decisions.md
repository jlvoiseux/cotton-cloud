# Decisions made during the rework

Where the implementation departs from, or settles an open point of, the rework plan.

## S3: a pass-through proxy in front of the store, for the Mac only

The plan serves S3 from the store directly. Once STS works, the AWS provider knows the
account ID and handles bucket tags through S3 Control: it passes the initial tags to
`CreateBucket` and reads them back with `ListTagsForResource`. SeaweedFS keeps neither, so
every bucket showed drift on re-plan.

Cotton Cloud now serves S3 Control's tagging operations as records, and clients on the
Mac reach S3 through a thin proxy (`internal/s3proxy`) that streams every request to the
store untouched. The proxy only watches `CreateBucket` (to record its tags) and
`DeleteBucket` (to drop them). Pods and containers on VPC networks still talk to the store
directly at `s3.cotton.internal:8333`. The data plane is still delegated.

## Endpoints come from the environment

`eval "$(cotton env)"` exports `AWS_ENDPOINT_URL` (Cotton Cloud) and
`AWS_ENDPOINT_URL_S3` (the proxy). The AWS provider, the S3 backend, the AWS CLI and the
SDKs all honor them, so the OpenTofu code has no Cotton-specific endpoint blocks. The only
setting it needs is path-style S3 addressing (`s3_use_path_style`, and
`-backend-config=use_path_style=true` at init). The API endpoint uses `localhost`, not
`127.0.0.1`: S3 Control prefixes the host with the account ID, and
`123456789012.localhost` resolves where an IP address cannot.

## Instances

Every Docker object carries `cotton.cloud/instance=<name>` and is named after the
instance (`cotton-s3`). A test instance (`cottone2e`) runs next to a developer's without
touching it, and `cotton reset` only removes its own instance's objects.
