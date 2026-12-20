package eks_test

import (
	"context"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func (f *fixture) nodegroup(name string, size int32, tags map[string]string) (*types.Nodegroup, error) {
	out, err := f.c.CreateNodegroup(context.Background(), &sdkeks.CreateNodegroupInput{
		ClusterName:   sdkaws.String("dev"),
		NodegroupName: sdkaws.String(name),
		NodeRole:      sdkaws.String("arn:aws:iam::123456789012:role/node"),
		Subnets:       f.subnets,
		ScalingConfig: &types.NodegroupScalingConfig{MinSize: sdkaws.Int32(0), MaxSize: sdkaws.Int32(size), DesiredSize: sdkaws.Int32(1)},
		Labels:        map[string]string{"role": name},
		Taints:        []types.Taint{{Key: sdkaws.String("dedicated"), Value: sdkaws.String(name), Effect: types.TaintEffectNoSchedule}},
		Tags:          tags,
	})
	if err != nil {
		return nil, err
	}
	return out.Nodegroup, nil
}

func TestNodegroupLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "dev")
	ng, err := f.nodegroup("game", 3, map[string]string{model.TagUDPPorts: "7000-7099", model.TagUDPHostPort: "17000"})
	if err != nil {
		t.Fatal(err)
	}
	if ng.Status != types.NodegroupStatusCreating || *ng.Version != "1.33" || !strings.HasPrefix(*ng.NodegroupArn, "arn:aws:eks:us-east-1:123456789012:nodegroup/dev/game/") {
		t.Errorf("created = %+v", ng)
	}
	var spec model.EKSNodegroupSpec
	o, _ := f.st.Get(model.KindEKSNodegroup, "dev/game")
	o.DecodeSpec(&spec)
	if spec.UDP == nil || *spec.UDP != (model.NodePorts{Start: 7000, Count: 100, HostStart: 17000}) {
		t.Errorf("UDP = %+v", spec.UDP)
	}

	list, err := f.c.ListNodegroups(ctx, &sdkeks.ListNodegroupsInput{ClusterName: sdkaws.String("dev")})
	if err != nil || len(list.Nodegroups) != 1 || list.Nodegroups[0] != "game" {
		t.Errorf("list = %v, %v", list, err)
	}
	tags, err := f.c.ListTagsForResource(ctx, &sdkeks.ListTagsForResourceInput{ResourceArn: ng.NodegroupArn})
	if err != nil || tags.Tags[model.TagUDPPorts] != "7000-7099" {
		t.Errorf("tags = %v, %v", tags, err)
	}

	// The cluster can't go while it has node groups.
	if _, err := f.c.DeleteCluster(ctx, &sdkeks.DeleteClusterInput{Name: sdkaws.String("dev")}); code(err) != "ResourceInUseException" {
		t.Errorf("delete cluster with node groups: %v", err)
	}

	// Converged: ACTIVE. A scaling update is in progress until the
	// reconciler catches up.
	f.st.UpdateStatus(model.KindEKSNodegroup, "dev/game", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1})
	up, err := f.c.UpdateNodegroupConfig(ctx, &sdkeks.UpdateNodegroupConfigInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game"),
		ScalingConfig: &types.NodegroupScalingConfig{MinSize: sdkaws.Int32(0), MaxSize: sdkaws.Int32(3), DesiredSize: sdkaws.Int32(3)}})
	if err != nil || up.Update.Status != types.UpdateStatusInProgress {
		t.Fatalf("update = %+v, %v", up, err)
	}
	d, _ := f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game")})
	if d.Nodegroup.Status != types.NodegroupStatusUpdating || *d.Nodegroup.ScalingConfig.DesiredSize != 3 {
		t.Errorf("during update: %s, %+v", d.Nodegroup.Status, d.Nodegroup.ScalingConfig)
	}
	f.st.UpdateStatus(model.KindEKSNodegroup, "dev/game", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 2})
	u, err := f.c.DescribeUpdate(ctx, &sdkeks.DescribeUpdateInput{Name: sdkaws.String("dev"), NodegroupName: sdkaws.String("game"), UpdateId: up.Update.Id})
	if err != nil || u.Update.Status != types.UpdateStatusSuccessful {
		t.Errorf("describe update = %+v, %v", u, err)
	}
	d, _ = f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game")})
	if d.Nodegroup.Status != types.NodegroupStatusActive || d.Nodegroup.Taints[0].Effect != types.TaintEffectNoSchedule || d.Nodegroup.Labels["role"] != "game" {
		t.Errorf("described = %+v", d.Nodegroup)
	}

	if _, err := f.c.DeleteNodegroup(ctx, &sdkeks.DeleteNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game")}); err != nil {
		t.Fatal(err)
	}
	d, _ = f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game")})
	if d.Nodegroup.Status != types.NodegroupStatusDeleting {
		t.Errorf("status after delete = %s", d.Nodegroup.Status)
	}
}

func TestNodegroupValidation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "dev")
	if _, err := f.nodegroup("a", 3, map[string]string{model.TagUDPPorts: "7000-7099"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.nodegroup("a", 3, nil); code(err) != "ResourceInUseException" {
		t.Errorf("duplicate: %v", err)
	}
	// a's nodes may publish 7000-7299.
	if _, err := f.nodegroup("b", 2, map[string]string{model.TagUDPPorts: "7000-7099", model.TagUDPHostPort: "7200"}); code(err) != "InvalidParameterException" {
		t.Errorf("overlapping host ports: %v", err)
	}
	if _, err := f.nodegroup("b", 2, map[string]string{model.TagUDPPorts: "7000-7099", model.TagUDPHostPort: "7300"}); err != nil {
		t.Errorf("adjacent host ports: %v", err)
	}
	// Growing a past 3 nodes would reach b's ports.
	if _, err := f.c.UpdateNodegroupConfig(ctx, &sdkeks.UpdateNodegroupConfigInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("a"),
		ScalingConfig: &types.NodegroupScalingConfig{MaxSize: sdkaws.Int32(4)}}); code(err) != "InvalidParameterException" {
		t.Errorf("max size into another group's ports: %v", err)
	}
	for _, rng := range []string{"7000", "x-y", "7100-7000", "1-5000"} {
		if _, err := f.nodegroup("c", 1, map[string]string{model.TagUDPPorts: rng}); code(err) != "InvalidParameterException" {
			t.Errorf("range %q: %v", rng, err)
		}
	}
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("c"),
		NodeRole: sdkaws.String("r"), Subnets: f.subnets, ScalingConfig: &types.NodegroupScalingConfig{MinSize: sdkaws.Int32(2), MaxSize: sdkaws.Int32(1), DesiredSize: sdkaws.Int32(1)}}); code(err) != "InvalidParameterException" {
		t.Errorf("min > max: %v", err)
	}
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("c"),
		NodeRole: sdkaws.String("r"), Subnets: f.subnets, LaunchTemplate: &types.LaunchTemplateSpecification{Name: sdkaws.String("lt")}}); code(err) != aws.NotImplementedCode {
		t.Errorf("launch template: %v", err)
	}
	if _, err := f.c.UpdateNodegroupConfig(ctx, &sdkeks.UpdateNodegroupConfigInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("a"),
		Labels: &types.UpdateLabelsPayload{AddOrUpdateLabels: map[string]string{"x": "y"}, RemoveLabels: []string{"role"}},
		Taints: &types.UpdateTaintsPayload{
			AddOrUpdateTaints: []types.Taint{{Key: sdkaws.String("y"), Value: sdkaws.String("1"), Effect: types.TaintEffectNoExecute}},
			RemoveTaints:      []types.Taint{{Key: sdkaws.String("dedicated"), Effect: types.TaintEffectNoSchedule}}}}); err != nil {
		t.Errorf("label update: %v", err)
	}
	ng, _ := f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("a")})
	if l := ng.Nodegroup.Labels; len(l) != 1 || l["x"] != "y" {
		t.Errorf("labels = %v", l)
	}
	if tt := ng.Nodegroup.Taints; len(tt) != 1 || *tt[0].Key != "y" || tt[0].Effect != types.TaintEffectNoExecute {
		t.Errorf("taints = %+v", tt)
	}
	if string(ng.Nodegroup.AmiType) != model.DefaultAMIType {
		t.Errorf("AMI type = %s", ng.Nodegroup.AmiType)
	}
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("c"),
		NodeRole: sdkaws.String("r"), Subnets: f.subnets, InstanceTypes: []string{"x9.huge"}}); code(err) != "InvalidParameterException" {
		t.Errorf("unknown instance type: %v", err)
	}
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("c"),
		NodeRole: sdkaws.String("r"), Subnets: f.subnets, AmiType: types.AMITypesWindowsCore2022X8664}); code(err) != aws.NotImplementedCode {
		t.Errorf("windows AMI: %v", err)
	}
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("c"),
		NodeRole: sdkaws.String("r"), Subnets: f.subnets, AmiType: types.AMITypesAl2023X8664Standard}); code(err) != aws.NotImplementedCode {
		t.Errorf("x86_64 AMI (nodes are arm64 only): %v", err)
	}
	if _, err := f.c.UpdateNodegroupVersion(ctx, &sdkeks.UpdateNodegroupVersionInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("a")}); code(err) != aws.NotImplementedCode {
		t.Errorf("version update: %v", err)
	}
	if _, err := f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("zz")}); code(err) != "ResourceNotFoundException" {
		t.Errorf("missing: %v", err)
	}
}

func TestNodegroupFixedPorts(t *testing.T) {
	f := setup(t)
	f.create(t, "dev")
	ng, err := f.nodegroup("p4", 1, map[string]string{model.TagPorts: "1666:31666/tcp 7777/udp"})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := f.st.Get(model.KindEKSNodegroup, model.NodegroupID("dev", *ng.NodegroupName))
	var spec model.EKSNodegroupSpec
	o.DecodeSpec(&spec)
	want := []model.FixedPort{{Host: 1666, Node: 31666, Protocol: "tcp"}, {Host: 7777, Node: 7777, Protocol: "udp"}}
	if len(spec.Ports) != 2 || spec.Ports[0] != want[0] || spec.Ports[1] != want[1] {
		t.Errorf("ports %+v", spec.Ports)
	}
	for tag, why := range map[string]string{
		"1666:30000/tcp":   "same host port",
		"7777/udp":         "same host port and protocol",
		"80:30080":         "no protocol",
		"80:30080/sctp":    "bad protocol",
		"70000/tcp":        "out of range",
		"80/tcp 80:81/tcp": "listed twice",
	} {
		if _, err := f.nodegroup("web", 1, map[string]string{model.TagPorts: tag}); code(err) != "InvalidParameterException" {
			t.Errorf("%s (%s): %v", tag, why, err)
		}
	}
	if _, err := f.nodegroup("web", 1, map[string]string{model.TagPorts: "1666/udp 80:30080/tcp"}); err != nil {
		t.Errorf("other protocol, other port: %v", err)
	}
	if _, err := f.nodegroup("game", 2, map[string]string{model.TagUDPPorts: "7700-7799"}); code(err) != "InvalidParameterException" {
		t.Errorf("UDP range over a fixed port: %v", err)
	}
}

func TestNodegroupNamesAndCottonTags(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "dev")
	f.create(t, "dev-a")
	if _, err := f.nodegroup("Game", 1, nil); code(err) != "InvalidParameterException" {
		t.Errorf("name that is not a DNS label: %v", err)
	}
	// Nodes of "a-b" in cluster "dev" and of "b" in cluster "dev-a" would
	// share their names.
	if _, err := f.c.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{ClusterName: sdkaws.String("dev-a"), NodegroupName: sdkaws.String("b"),
		NodeRole: sdkaws.String("arn:aws:iam::123456789012:role/node"), Subnets: f.subnets}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.nodegroup("a-b", 1, nil); code(err) != "InvalidParameterException" {
		t.Errorf("clashing node names: %v", err)
	}

	ng, err := f.nodegroup("game", 1, map[string]string{model.TagMemory: "1Gi"})
	if err != nil {
		t.Fatal(err)
	}
	again, _ := f.c.DescribeNodegroup(ctx, &sdkeks.DescribeNodegroupInput{ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game")})
	asg := *ng.Resources.AutoScalingGroups[0].Name
	if asg != *again.Nodegroup.Resources.AutoScalingGroups[0].Name || !strings.HasPrefix(asg, "eks-game-") {
		t.Errorf("auto scaling group name %s, then %s", asg, *again.Nodegroup.Resources.AutoScalingGroups[0].Name)
	}
	if _, err := f.c.UntagResource(ctx, &sdkeks.UntagResourceInput{ResourceArn: ng.NodegroupArn, TagKeys: []string{model.TagMemory}}); code(err) != "InvalidParameterException" {
		t.Errorf("removing a Cotton Cloud tag: %v", err)
	}
	if _, err := f.c.TagResource(ctx, &sdkeks.TagResourceInput{ResourceArn: ng.NodegroupArn, Tags: map[string]string{model.TagMemory: "1Gi"}}); err != nil {
		t.Errorf("same value: %v", err)
	}
}
