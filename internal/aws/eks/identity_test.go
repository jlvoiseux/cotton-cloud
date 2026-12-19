package eks_test

import (
	"context"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/eks"
)

func TestPodIdentityAssociations(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "tools")
	out, err := f.c.CreatePodIdentityAssociation(ctx, &sdkeks.CreatePodIdentityAssociationInput{
		ClusterName: sdkaws.String("tools"), Namespace: sdkaws.String("horde"), ServiceAccount: sdkaws.String("horde-server"),
		RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/horde"), Tags: map[string]string{"env": "tools"}})
	if err != nil {
		t.Fatal(err)
	}
	a := out.Association
	if *a.AssociationArn != "arn:aws:eks:us-east-1:123456789012:podidentityassociation/tools/"+*a.AssociationId {
		t.Errorf("arn %s", *a.AssociationArn)
	}
	if _, err := f.c.CreatePodIdentityAssociation(ctx, &sdkeks.CreatePodIdentityAssociationInput{
		ClusterName: sdkaws.String("tools"), Namespace: sdkaws.String("horde"), ServiceAccount: sdkaws.String("horde-server"),
		RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/other")}); code(err) != "ResourceInUseException" {
		t.Errorf("duplicate: %v", err)
	}
	if spec, ok := eks.PodIdentityRole(f.st, "tools", "horde", "horde-server"); !ok || spec.RoleARN != "arn:aws:iam::123456789012:role/horde" {
		t.Errorf("lookup %+v %v", spec, ok)
	}
	if _, err := f.c.UpdatePodIdentityAssociation(ctx, &sdkeks.UpdatePodIdentityAssociationInput{ClusterName: sdkaws.String("tools"),
		AssociationId: a.AssociationId, RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/horde2")}); err != nil {
		t.Fatal(err)
	}
	d, err := f.c.DescribePodIdentityAssociation(ctx, &sdkeks.DescribePodIdentityAssociationInput{ClusterName: sdkaws.String("tools"), AssociationId: a.AssociationId})
	if err != nil || *d.Association.RoleArn != "arn:aws:iam::123456789012:role/horde2" || d.Association.Tags["env"] != "tools" {
		t.Errorf("describe %+v %v", d, err)
	}
	tags, err := f.c.ListTagsForResource(ctx, &sdkeks.ListTagsForResourceInput{ResourceArn: a.AssociationArn})
	if err != nil || tags.Tags["env"] != "tools" {
		t.Errorf("tags %v %v", tags, err)
	}
	list, _ := f.c.ListPodIdentityAssociations(ctx, &sdkeks.ListPodIdentityAssociationsInput{ClusterName: sdkaws.String("tools"), Namespace: sdkaws.String("horde")})
	if len(list.Associations) != 1 {
		t.Errorf("list %+v", list.Associations)
	}
	if _, err := f.c.DeletePodIdentityAssociation(ctx, &sdkeks.DeletePodIdentityAssociationInput{ClusterName: sdkaws.String("tools"), AssociationId: a.AssociationId}); err != nil {
		t.Fatal(err)
	}
	if _, ok := eks.PodIdentityRole(f.st, "tools", "horde", "horde-server"); ok {
		t.Error("deleted association still found")
	}
}

func TestAccessEntries(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "tools")
	principal := "arn:aws:iam::123456789012:role/ci"
	if _, err := f.c.CreateAccessEntry(ctx, &sdkeks.CreateAccessEntryInput{ClusterName: sdkaws.String("tools"),
		PrincipalArn: sdkaws.String(principal), KubernetesGroups: []string{"deployers"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.c.CreateAccessEntry(ctx, &sdkeks.CreateAccessEntryInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal)}); code(err) != "ResourceInUseException" {
		t.Errorf("duplicate: %v", err)
	}
	d, err := f.c.DescribeAccessEntry(ctx, &sdkeks.DescribeAccessEntryInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal)})
	if err != nil || *d.AccessEntry.Username != principal || d.AccessEntry.KubernetesGroups[0] != "deployers" || *d.AccessEntry.Type != "STANDARD" {
		t.Fatalf("describe %+v %v", d, err)
	}
	policy := "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
	if _, err := f.c.AssociateAccessPolicy(ctx, &sdkeks.AssociateAccessPolicyInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal),
		PolicyArn: sdkaws.String(policy), AccessScope: &types.AccessScope{Type: types.AccessScopeTypeCluster}}); err != nil {
		t.Fatal(err)
	}
	pols, _ := f.c.ListAssociatedAccessPolicies(ctx, &sdkeks.ListAssociatedAccessPoliciesInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal)})
	if len(pols.AssociatedAccessPolicies) != 1 || *pols.AssociatedAccessPolicies[0].PolicyArn != policy {
		t.Errorf("policies %+v", pols)
	}
	if _, err := f.c.DisassociateAccessPolicy(ctx, &sdkeks.DisassociateAccessPolicyInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal), PolicyArn: sdkaws.String(policy)}); err != nil {
		t.Error(err)
	}
	entries, _ := f.c.ListAccessEntries(ctx, &sdkeks.ListAccessEntriesInput{ClusterName: sdkaws.String("tools")})
	if len(entries.AccessEntries) != 1 {
		t.Errorf("entries %v", entries.AccessEntries)
	}
	if _, err := f.c.AssociateAccessPolicy(ctx, &sdkeks.AssociateAccessPolicyInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal),
		PolicyArn: sdkaws.String("arn:aws:iam::aws:policy/AdministratorAccess"), AccessScope: &types.AccessScope{Type: types.AccessScopeTypeCluster}}); code(err) != "InvalidParameterException" {
		t.Errorf("IAM policy as an access policy: %v", err)
	}
	if _, err := f.c.DeleteAccessEntry(ctx, &sdkeks.DeleteAccessEntryInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal)}); err != nil {
		t.Error(err)
	}
	if _, err := f.c.DescribeAccessEntry(ctx, &sdkeks.DescribeAccessEntryInput{ClusterName: sdkaws.String("tools"), PrincipalArn: sdkaws.String(principal)}); code(err) != "ResourceNotFoundException" {
		t.Errorf("deleted: %v", err)
	}
}
