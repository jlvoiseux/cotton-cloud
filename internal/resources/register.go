package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterAll(reg *core.SchemaRegistry) {
	RegisterNetwork(reg)
	RegisterSubnet(reg)
	RegisterRouteTable(reg)
	RegisterRouteTableAssociation(reg)
	RegisterSecurityGroup(reg)
	RegisterInternetGateway(reg)
	RegisterElasticAddress(reg)
	RegisterNATGateway(reg)
	RegisterLoadBalancer(reg)
	RegisterTargetGroup(reg)
	RegisterListener(reg)
	RegisterContainerCluster(reg)
	RegisterTaskDefinition(reg)
	RegisterContainerService(reg)
	RegisterContainerRegistry(reg)
	RegisterRole(reg)
	RegisterPolicy(reg)
	RegisterPolicyBinding(reg)
	RegisterBucket(reg)
	RegisterTable(reg)
}
