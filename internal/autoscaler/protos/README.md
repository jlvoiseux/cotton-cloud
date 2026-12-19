# externalgrpc protocol

`externalgrpc.proto` is copied from the Kubernetes cluster autoscaler, tag
`cluster-autoscaler-1.34.1`, `cluster-autoscaler/cloudprovider/externalgrpc/protos`:
https://github.com/kubernetes/autoscaler

One change: the fields holding Kubernetes messages (Node, Pod, Time,
Duration) are `bytes`, carrying those messages' protobuf encoding. That is
the same on the wire, and avoids linking the Kubernetes types into the
protobuf registry (they no longer implement its Message interface). The Go
code is generated with protoc-gen-go v1.36.12 and protoc-gen-go-grpc
v1.5.1:

    protoc --go_out=. --go_opt=paths=source_relative       --go-grpc_out=. --go-grpc_opt=paths=source_relative externalgrpc.proto

Copyright 2022 The Kubernetes Authors, licensed under the Apache License,
Version 2.0 (see the headers of the files). Cotton Cloud serves this
protocol so the upstream cluster autoscaler can scale its node groups.
