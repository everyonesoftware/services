using System.Text.Json;
using Services.Core;
using Xunit;
namespace Services.Core.Tests;
public sealed class PublisherPolicyTests
{
 [Fact] public void Exact_repository_match_marks_project_but_not_similarly_named_image(){
 var connection=JsonSerializer.Deserialize<PublisherConnection>("{\"repository\":{\"fullName\":\"acme/site\"},\"imageRepository\":\"ghcr.io/acme/site\",\"state\":\"verified\",\"reconciliation\":{\"state\":\"identity_mismatch\"}}",new JsonSerializerOptions(JsonSerializerDefaults.Web))!;
 var projects=new[]{new Project{Name="site",Status="healthy",Containers=[new(){Image="ghcr.io/acme/site:latest"}]},new Project{Name="other",Status="healthy",Containers=[new(){Image="ghcr.io/acme/site-other:latest"}]}};
 var result=PublisherPolicy.WithStatus(projects,new(){Available=true,Connections=[connection]});Assert.True(result[0].NeedsAttention);Assert.Contains("identity_mismatch",Assert.Single(result[0].PublisherAttention));Assert.False(result[1].NeedsAttention);Assert.Equal("healthy",result[0].Status);
 }
 [Theory]
 [InlineData("ghcr.io/acme/site@sha256:abcd", "ghcr.io/acme/site", true)]
 [InlineData("registry.local:5000/acme/site:v2", "registry.local:5000/acme/site", true)]
 [InlineData("ghcr.io/acme/site-other:latest", "ghcr.io/acme/site", false)]
 [InlineData("", "", false)]
 public void Awaiting_publication_matches_only_nonempty_exact_repository(string image,string repository,bool expected){
 var connection=JsonSerializer.Deserialize<PublisherConnection>("{\"repository\":{\"fullName\":\"acme/site\"},\"reconciliation\":{\"state\":\"awaiting_publication\"}}",new JsonSerializerOptions(JsonSerializerDefaults.Web))! with{ImageRepository=repository};
 var project=new Project{Name="site",Status="healthy",Containers=[new(){Image=image}]};
 var result=Assert.Single(PublisherPolicy.WithStatus([project],new(){Available=true,Connections=[connection]}));Assert.Equal(expected,result.NeedsAttention);Assert.Equal("healthy",result.Status);
 }
 [Fact] public void Unavailable_status_does_not_invent_a_publisher_failure(){var p=new Project{Name="site",Status="healthy"};Assert.False(PublisherPolicy.WithStatus([p],null)[0].NeedsAttention);}
}
