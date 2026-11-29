using Services.Core;
using Xunit;
namespace Services.Core.Tests;
public sealed class ProjectPolicyTests {
 [Fact] public void Running_without_healthcheck_is_unverified_not_healthy_or_attention(){var p=new Project{Status="running",Containers=[new(){State="running"}]};Assert.False(p.NeedsAttention);Assert.Equal("Running · health unverified",ProjectPolicy.Summary([p]));}
 [Fact] public void Updates_require_compose_identity_and_block_active_operations(){var p=new Project{Name="site",Status="healthy",UpdateAvailable=true,Containers=[new(){Id="1",Project="site",Service="web",UpdateAvailable=true}]};Assert.True(p.CanUpdate);Assert.False((p with{Name="Standalone"}).CanUpdate);Assert.False((p with{Containers=[new(){Id="1",UpdateAvailable=true}]}).CanUpdate);var result=ProjectPolicy.WithOperations([p],[new(){Project="site",State="running"}]);Assert.Equal("running",Assert.Single(result).UpdateState);Assert.False(result[0].CanUpdate);}
 [Fact] public void Unhealthy_projects_are_never_summarized_as_all_healthy_without_incidents(){Assert.Equal("Projects need attention",ProjectPolicy.Summary([new(){Status="unhealthy"}]));}
}
