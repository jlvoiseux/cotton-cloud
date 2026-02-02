package mappers

import (
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type AutoScalingMapper struct{}

func NewAutoScalingMapper() *AutoScalingMapper {
	return &AutoScalingMapper{}
}

func (m *AutoScalingMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "RegisterScalableTarget":
		return m.registerScalableTarget(params, store, id)
	case "DescribeScalableTargets":
		return m.describeScalableTargets(params, store, id)
	case "DeregisterScalableTarget":
		return m.deregisterScalableTarget(params, store)
	case "PutScalingPolicy":
		return m.putScalingPolicy(params, store, id)
	case "DescribeScalingPolicies":
		return m.describeScalingPolicies(params, store, id)
	case "DeleteScalingPolicy":
		return m.deleteScalingPolicy(params, store)
	default:
		return nil, fmt.Errorf("ApplicationAutoScaling action not implemented: %s", action)
	}
}

func (m *AutoScalingMapper) registerScalableTarget(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	resourceID, _ := params["ResourceId"].(string)
	scalableDimension, _ := params["ScalableDimension"].(string)
	serviceNamespace, _ := params["ServiceNamespace"].(string)
	minCapacity := 0
	if v, ok := params["MinCapacity"].(float64); ok {
		minCapacity = int(v)
	}
	maxCapacity := 0
	if v, ok := params["MaxCapacity"].(float64); ok {
		maxCapacity = int(v)
	}

	if resourceID == "" {
		return nil, &core.InvalidParameterError{Field: "ResourceId", Message: "ResourceId is required"}
	}

	// Use resourceID+dimension as unique name
	name := resourceID + "/" + scalableDimension

	// Check if target already exists (update case)
	existing, err := store.GetByName("scaling-target", name)
	if err == nil {
		store.Update(existing.URN, map[string]any{
			"MinCapacity": minCapacity,
			"MaxCapacity": maxCapacity,
		})
		return map[string]any{}, nil
	}

	r, err := store.Create("scaling-target", name, map[string]any{
		"ResourceID":        resourceID,
		"ScalableDimension": scalableDimension,
		"ServiceNamespace":  serviceNamespace,
		"MinCapacity":       minCapacity,
		"MaxCapacity":       maxCapacity,
	})
	if err != nil {
		return nil, err
	}

	roleARN := id.AutoScalingARN()
	store.SetProviderID(r.URN, "aws", resourceID)
	store.SetProviderARN(r.URN, "aws", roleARN)

	return map[string]any{}, nil
}

func (m *AutoScalingMapper) describeScalableTargets(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	serviceNamespace, _ := params["ServiceNamespace"].(string)

	var resourceIds []string
	if ids, ok := params["ResourceIds"].([]any); ok {
		for _, v := range ids {
			if s, ok := v.(string); ok {
				resourceIds = append(resourceIds, s)
			}
		}
	}

	resourceIdSet := make(map[string]bool)
	for _, rid := range resourceIds {
		resourceIdSet[rid] = true
	}

	var targets []map[string]any
	for _, r := range store.List("scaling-target") {
		ns, _ := r.Spec["ServiceNamespace"].(string)
		if serviceNamespace != "" && ns != serviceNamespace {
			continue
		}

		rid, _ := r.Spec["ResourceID"].(string)
		if len(resourceIdSet) > 0 && !resourceIdSet[rid] {
			continue
		}

		roleARN := id.AutoScalingARN()
		if arn, ok := r.ProviderARN["aws"]; ok {
			roleARN = arn
		}

		targets = append(targets, map[string]any{
			"ResourceId":        rid,
			"ScalableDimension": r.Spec["ScalableDimension"],
			"ServiceNamespace":  ns,
			"MinCapacity":       r.Spec["MinCapacity"],
			"MaxCapacity":       r.Spec["MaxCapacity"],
			"RoleARN":           roleARN,
			"CreationTime":      float64(r.CreatedAt.Unix()),
		})
	}

	return map[string]any{
		"ScalableTargets": targets,
	}, nil
}

func (m *AutoScalingMapper) deregisterScalableTarget(params map[string]any, store *core.Store) (any, error) {
	resourceID, _ := params["ResourceId"].(string)
	scalableDimension, _ := params["ScalableDimension"].(string)

	name := resourceID + "/" + scalableDimension
	r, err := store.GetByName("scaling-target", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *AutoScalingMapper) putScalingPolicy(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	policyName, _ := params["PolicyName"].(string)
	resourceID, _ := params["ResourceId"].(string)
	scalableDimension, _ := params["ScalableDimension"].(string)
	serviceNamespace, _ := params["ServiceNamespace"].(string)
	policyType, _ := params["PolicyType"].(string)
	if policyType == "" {
		policyType = "TargetTrackingScaling"
	}
	targetTrackingConfig, _ := params["TargetTrackingScalingPolicyConfiguration"].(map[string]any)

	if policyName == "" {
		return nil, &core.InvalidParameterError{Field: "PolicyName", Message: "PolicyName is required"}
	}

	// Use namespace/resourceID/dimension/policyName as unique name
	name := serviceNamespace + "/" + resourceID + "/" + scalableDimension + "/" + policyName

	// Check for existing policy (update case)
	existing, err := store.GetByName("scaling-policy", name)
	if err == nil {
		updates := map[string]any{
			"PolicyType": policyType,
		}
		if targetTrackingConfig != nil {
			updates["TargetTrackingConfig"] = targetTrackingConfig
		}
		store.Update(existing.URN, updates)

		policyARN := existing.ProviderARN["aws"]
		return map[string]any{
			"PolicyARN": policyARN,
			"Alarms":    []map[string]any{},
		}, nil
	}

	r, err := store.Create("scaling-policy", name, map[string]any{
		"Name":                policyName,
		"ResourceID":         resourceID,
		"ScalableDimension":  scalableDimension,
		"ServiceNamespace":   serviceNamespace,
		"PolicyType":         policyType,
		"TargetTrackingConfig": targetTrackingConfig,
	})
	if err != nil {
		return nil, err
	}

	policyARN := fmt.Sprintf("arn:%s:autoscaling:%s:%s:scalingPolicy:%s:resource/%s/%s:policyName/%s",
		id.Partition, id.Region, id.AccountID, generatePolicyID(), serviceNamespace, resourceID, policyName)
	store.SetProviderARN(r.URN, "aws", policyARN)
	store.SetProviderID(r.URN, "aws", policyName)

	return map[string]any{
		"PolicyARN": policyARN,
		"Alarms":    []map[string]any{},
	}, nil
}

func generatePolicyID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func (m *AutoScalingMapper) describeScalingPolicies(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	serviceNamespace, _ := params["ServiceNamespace"].(string)
	resourceID, _ := params["ResourceId"].(string)

	var policyNames []string
	if names, ok := params["PolicyNames"].([]any); ok {
		for _, v := range names {
			if s, ok := v.(string); ok {
				policyNames = append(policyNames, s)
			}
		}
	}

	policyNameSet := make(map[string]bool)
	for _, n := range policyNames {
		policyNameSet[n] = true
	}

	var policies []map[string]any
	for _, r := range store.List("scaling-policy") {
		ns, _ := r.Spec["ServiceNamespace"].(string)
		if serviceNamespace != "" && ns != serviceNamespace {
			continue
		}

		rid, _ := r.Spec["ResourceID"].(string)
		if resourceID != "" && rid != resourceID {
			continue
		}

		name, _ := r.Spec["Name"].(string)
		if len(policyNameSet) > 0 && !policyNameSet[name] {
			continue
		}

		policy := map[string]any{
			"PolicyName":        name,
			"PolicyARN":         r.ProviderARN["aws"],
			"ResourceId":        rid,
			"ScalableDimension": r.Spec["ScalableDimension"],
			"ServiceNamespace":  ns,
			"PolicyType":        r.Spec["PolicyType"],
			"CreationTime":      float64(r.CreatedAt.Unix()),
			"Alarms":            []map[string]any{},
		}

		if cfg, ok := r.Spec["TargetTrackingConfig"].(map[string]any); ok {
			policy["TargetTrackingScalingPolicyConfiguration"] = cfg
		}

		policies = append(policies, policy)
	}

	return map[string]any{
		"ScalingPolicies": policies,
	}, nil
}

func (m *AutoScalingMapper) deleteScalingPolicy(params map[string]any, store *core.Store) (any, error) {
	policyName, _ := params["PolicyName"].(string)
	resourceID, _ := params["ResourceId"].(string)
	scalableDimension, _ := params["ScalableDimension"].(string)
	serviceNamespace, _ := params["ServiceNamespace"].(string)

	name := serviceNamespace + "/" + resourceID + "/" + scalableDimension + "/" + policyName
	r, err := store.GetByName("scaling-policy", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}
