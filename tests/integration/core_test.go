package integration

import (
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
)

func TestFullResourceGraphLifecycle(t *testing.T) {
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	s := core.NewStore(reg)

	// Track all URNs for reverse-order deletion
	var urns []string
	create := func(resType, name string, spec map[string]any) *core.Resource {
		r, err := s.Create(resType, name, spec)
		if err != nil {
			t.Fatalf("Create %s %q: %v", resType, name, err)
		}
		urns = append(urns, r.URN)
		return r
	}

	// === Networking ===
	vpc := create("network", "main-vpc", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	pubSub1 := create("subnet", "pub-1a", map[string]any{
		"NetworkRef": vpc.URN, "CIDRBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	})
	pubSub2 := create("subnet", "pub-1b", map[string]any{
		"NetworkRef": vpc.URN, "CIDRBlock": "10.0.2.0/24", "AvailabilityZone": "us-east-1b",
	})
	privSub1 := create("subnet", "priv-1a", map[string]any{
		"NetworkRef": vpc.URN, "CIDRBlock": "10.0.3.0/24", "AvailabilityZone": "us-east-1a",
	})
	privSub2 := create("subnet", "priv-1b", map[string]any{
		"NetworkRef": vpc.URN, "CIDRBlock": "10.0.4.0/24", "AvailabilityZone": "us-east-1b",
	})

	create("internet-gateway", "main-igw", map[string]any{})
	eip := create("elastic-address", "nat-eip", map[string]any{})
	natgw := create("nat-gateway", "main-nat", map[string]any{
		"SubnetRef": pubSub1.URN, "ElasticAddressRef": eip.URN,
	})

	pubRT := create("route-table", "pub-rt", map[string]any{"NetworkRef": vpc.URN})
	privRT := create("route-table", "priv-rt", map[string]any{"NetworkRef": vpc.URN})
	create("route-table-association", "pub-rta-1", map[string]any{
		"SubnetRef": pubSub1.URN, "RouteTableRef": pubRT.URN,
	})
	create("route-table-association", "pub-rta-2", map[string]any{
		"SubnetRef": pubSub2.URN, "RouteTableRef": pubRT.URN,
	})
	create("route-table-association", "priv-rta-1", map[string]any{
		"SubnetRef": privSub1.URN, "RouteTableRef": privRT.URN,
	})
	create("route-table-association", "priv-rta-2", map[string]any{
		"SubnetRef": privSub2.URN, "RouteTableRef": privRT.URN,
	})

	// === Security Groups ===
	albSG := create("security-group", "alb-sg", map[string]any{
		"NetworkRef": vpc.URN, "Description": "ALB SG",
		"IngressRules": []map[string]any{
			{"Protocol": "tcp", "FromPort": 80, "ToPort": 80, "CIDRBlocks": []string{"0.0.0.0/0"}},
		},
		"EgressRules": []map[string]any{
			{"Protocol": "-1", "FromPort": 0, "ToPort": 0, "CIDRBlocks": []string{"0.0.0.0/0"}},
		},
	})
	ecsSG := create("security-group", "ecs-sg", map[string]any{
		"NetworkRef": vpc.URN, "Description": "ECS SG",
		"EgressRules": []map[string]any{
			{"Protocol": "-1", "FromPort": 0, "ToPort": 0, "CIDRBlocks": []string{"0.0.0.0/0"}},
		},
	})

	// === Identity ===
	execRole := create("role", "ecs-exec-role", map[string]any{"Name": "ecs-exec-role"})
	taskRole := create("role", "ecs-task-role", map[string]any{"Name": "ecs-task-role"})
	codeRole := create("role", "codebuild-role", map[string]any{"Name": "codebuild-role"})
	deployRole := create("role", "codedeploy-role", map[string]any{"Name": "codedeploy-role"})
	pipeRole := create("role", "pipeline-role", map[string]any{"Name": "pipeline-role"})

	pol := create("policy", "ecs-policy", map[string]any{
		"Name": "ecs-policy", "PolicyDocument": "{}",
	})
	create("policy-binding", "exec-bind", map[string]any{
		"RoleRef": execRole.URN, "PolicyRef": pol.URN,
	})
	create("policy-binding", "task-bind", map[string]any{
		"RoleRef": taskRole.URN, "PolicyRef": pol.URN,
	})

	// === Load Balancing ===
	serverLB := create("load-balancer", "server-lb", map[string]any{
		"Name": "server-lb", "SubnetRefs": []string{pubSub1.URN, pubSub2.URN},
		"SecurityGroupRefs": []string{albSG.URN},
	})
	clientLB := create("load-balancer", "client-lb", map[string]any{
		"Name": "client-lb", "SubnetRefs": []string{pubSub1.URN, pubSub2.URN},
		"SecurityGroupRefs": []string{albSG.URN},
	})
	serverTG := create("target-group", "server-tg", map[string]any{
		"Name": "server-tg", "Port": 80, "Protocol": "HTTP", "NetworkRef": vpc.URN,
	})
	clientTG := create("target-group", "client-tg", map[string]any{
		"Name": "client-tg", "Port": 80, "Protocol": "HTTP", "NetworkRef": vpc.URN,
	})
	create("listener", "server-listener", map[string]any{
		"LoadBalancerRef": serverLB.URN, "Port": 80, "Protocol": "HTTP",
		"DefaultActions": []map[string]any{{"Type": "forward"}},
	})
	create("listener", "client-listener", map[string]any{
		"LoadBalancerRef": clientLB.URN, "Port": 80, "Protocol": "HTTP",
		"DefaultActions": []map[string]any{{"Type": "forward"}},
	})

	// === Containers ===
	cluster := create("container-cluster", "main-cluster", map[string]any{"Name": "main-cluster"})
	serverTD := create("task-definition", "server-td", map[string]any{
		"Family":           "server",
		"CPU":              "256",
		"Memory":           "512",
		"ExecutionRoleRef": execRole.URN,
		"TaskRoleRef":      taskRole.URN,
		"ContainerDefinitions": []map[string]any{
			{"name": "server", "image": "nginx", "portMappings": []any{map[string]any{"containerPort": 80}}},
		},
	})
	clientTD := create("task-definition", "client-td", map[string]any{
		"Family":           "client",
		"ExecutionRoleRef": execRole.URN,
		"ContainerDefinitions": []map[string]any{
			{"name": "client", "image": "node:18"},
		},
	})
	create("container-service", "server-svc", map[string]any{
		"Name": "server-svc", "ClusterRef": cluster.URN, "TaskDefinitionRef": serverTD.URN,
		"DesiredCount": 2, "SubnetRefs": []string{privSub1.URN, privSub2.URN},
		"SecurityGroupRefs": []string{ecsSG.URN}, "TargetGroupRef": serverTG.URN,
	})
	create("container-service", "client-svc", map[string]any{
		"Name": "client-svc", "ClusterRef": cluster.URN, "TaskDefinitionRef": clientTD.URN,
		"DesiredCount": 1, "SubnetRefs": []string{privSub1.URN},
		"SecurityGroupRefs": []string{ecsSG.URN}, "TargetGroupRef": clientTG.URN,
	})

	// === Container Registry ===
	create("container-registry", "server-repo", map[string]any{"Name": "server-repo"})
	create("container-registry", "client-repo", map[string]any{"Name": "client-repo"})

	// === Storage ===
	create("bucket", "artifacts", map[string]any{"Name": "artifacts-bucket"})
	create("bucket", "logs", map[string]any{"Name": "logs-bucket"})
	create("table", "products", map[string]any{
		"Name": "products", "HashKey": "productId",
		"Attributes": []map[string]any{{"AttributeName": "productId", "AttributeType": "S"}},
	})

	// === Monitoring ===
	create("log-group", "server-logs", map[string]any{"Name": "/ecs/server"})
	create("log-group", "client-logs", map[string]any{"Name": "/ecs/client"})
	create("metric-alarm", "server-cpu", map[string]any{
		"Name": "server-cpu-alarm", "Namespace": "AWS/ECS", "MetricName": "CPUUtilization",
	})
	create("metric-alarm", "client-cpu", map[string]any{
		"Name": "client-cpu-alarm", "Namespace": "AWS/ECS", "MetricName": "CPUUtilization",
	})

	// === Messaging ===
	create("topic", "alerts", map[string]any{"Name": "deploy-alerts"})

	// === CI/CD ===
	create("build-project", "server-build", map[string]any{
		"Name": "server-build", "ServiceRoleRef": codeRole.URN,
	})
	create("build-project", "client-build", map[string]any{
		"Name": "client-build", "ServiceRoleRef": codeRole.URN,
	})
	deployApp := create("deploy-application", "main-deploy", map[string]any{"Name": "main-deploy"})
	create("deploy-group", "main-dg", map[string]any{
		"Name": "main-dg", "ApplicationRef": deployApp.URN, "ServiceRoleRef": deployRole.URN,
	})
	create("pipeline", "main-pipe", map[string]any{
		"Name": "main-pipeline", "RoleRef": pipeRole.URN,
		"Stages": []map[string]any{{"name": "Source"}, {"name": "Build"}, {"name": "Deploy"}},
	})

	// === Scaling ===
	create("scaling-target", "server-target", map[string]any{
		"ResourceID": "service/main-cluster/server-svc", "ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace": "ecs", "MinCapacity": 1, "MaxCapacity": 4,
	})
	create("scaling-target", "client-target", map[string]any{
		"ResourceID": "service/main-cluster/client-svc", "ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace": "ecs", "MinCapacity": 1, "MaxCapacity": 4,
	})
	create("scaling-policy", "server-policy", map[string]any{
		"Name": "server-cpu-tracking", "ResourceID": "service/main-cluster/server-svc",
		"ScalableDimension": "ecs:service:DesiredCount", "ServiceNamespace": "ecs",
	})
	create("scaling-policy", "client-policy", map[string]any{
		"Name": "client-cpu-tracking", "ResourceID": "service/main-cluster/client-svc",
		"ScalableDimension": "ecs:service:DesiredCount", "ServiceNamespace": "ecs",
	})

	// Verify total count is reasonable (URNs we created + auto-created default RT + SG)
	totalCreated := len(urns) + 2 // +2 for auto-created default RT and SG
	if s.Count() != totalCreated {
		t.Errorf("store count = %d, want %d", s.Count(), totalCreated)
	}

	// Verify some key outputs
	if serverTD.Outputs["Revision"] != 1 {
		t.Errorf("server task def Revision = %v, want 1", serverTD.Outputs["Revision"])
	}
	if clientTD.Outputs["Revision"] != 1 {
		t.Errorf("client task def Revision = %v, want 1", clientTD.Outputs["Revision"])
	}
	if natgw.Outputs["PublicIP"] == nil {
		t.Error("NAT GW should have PublicIP")
	}

	// Delete in reverse order
	for i := len(urns) - 1; i >= 0; i-- {
		if err := s.Delete(urns[i]); err != nil {
			t.Fatalf("Delete %s: %v", urns[i], err)
		}
	}

	if s.Count() != 0 {
		t.Errorf("store should be empty after cleanup, got %d", s.Count())
	}
}
