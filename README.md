# Cotton Cloud

A local cloud infrastructure simulator written in Go. It is being reworked from an
ECS-focused experiment into a local AWS for EKS clusters and the managed services
around them (S3, ECR, RDS, ElastiCache, DocumentDB, CloudWatch), driven by OpenTofu
through the AWS API.

The ECS sample, ECS, load balancers, App Autoscaling and the Code* services are gone.
Only the protocol layer, the shared API errors and the HTTP server were kept.

## License

BSD 3-Clause License
