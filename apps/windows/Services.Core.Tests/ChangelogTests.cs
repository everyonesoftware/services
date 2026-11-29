using System.Net;
using System.Text;
using Services.Core;
using Xunit;
namespace Services.Core.Tests;
public sealed class ChangelogTests
{
 const string Old="1111111111111111111111111111111111111111",New="2222222222222222222222222222222222222222";
 [Fact] public async Task Exact_source_range_collects_all_pages_groups_real_subjects_and_keeps_details(){var h=new Handler();using var http=new HttpClient(h);var client=new ChangelogClient(http);var notes=await client.LoadAsync(Old,new Version(0,1,20),default);Assert.Equal(101,notes.Commits.Count);Assert.Equal(100,notes.Improvements.Count);Assert.Equal("Preserve sessions",Assert.Single(notes.Fixes));Assert.Contains(h.Urls,u=>u.Contains(Old+"..."+New)&&u.EndsWith("page=2"));Assert.DoesNotContain(h.Urls,u=>u.Contains("latest"));}
 [Fact] public async Task Missing_source_and_mismatched_manifest_are_unavailable_not_empty_notes(){var h=new Handler{BadManifest=true};using var http=new HttpClient(h);var client=new ChangelogClient(http);await Assert.ThrowsAsync<InvalidDataException>(()=>client.LoadAsync(Old,new(0,1,20),default));Assert.DoesNotContain(h.Urls,u=>u.Contains("compare"));await Assert.ThrowsAsync<InvalidDataException>(()=>client.LoadAsync("unknown",new(0,1,20),default));}
 [Fact] public async Task Incomplete_compare_is_rejected(){var h=new Handler{Truncated=true};using var http=new HttpClient(h);await Assert.ThrowsAsync<InvalidDataException>(()=>new ChangelogClient(http).LoadAsync(Old,new(0,1,20),default));}
 [Fact] public void Grouping_strips_prefixes_omits_known_other_platform_and_preserves_originals(){var n=ChangeNotes.FromCommits(Old,New,[new("a","[verified] feat(windows): Inspect projects"),new("b","fix: Preserve session"),new("c","docs: Update README"),new("d","feat(android): Add bottom nav"),new("e","Improve monitoring")]);Assert.Equal(new[]{"Inspect projects","Improve monitoring"},n.Improvements);Assert.Equal("Preserve session",Assert.Single(n.Fixes));Assert.Equal(5,n.Commits.Count);}
 [Fact] public void Grouping_retains_shared_build_and_chore_changes_without_losing_original_details()
 {
  ChangeCommit[] commits=[new("a","build: Refresh shared dependencies"),new("b","chore(shared): Harden release metadata"),new("c","build(windows): Package native resources"),new("d","chore: Align source identities")];
  var notes=ChangeNotes.FromCommits(Old,New,commits);
  Assert.Equal(new[]{"Refresh shared dependencies","Harden release metadata","Package native resources","Align source identities"},notes.Improvements);
  Assert.Equal(commits,notes.Commits);
  Assert.Empty(notes.Fixes);
 }
 [Theory]
 [InlineData("docs(windows): Update guidance")]
 [InlineData("ci: Validate packages")]
 [InlineData("build(android): Refresh SDK")]
 [InlineData("chore(web): Refresh assets")]
 [InlineData("build(android)!: Change toolchain")]
 [InlineData("[verified] FIX(WEB)!: Replace layout")]
 public void Grouping_excludes_documentation_ci_and_explicit_other_platform_scopes(string subject)
 {
  var commit=new ChangeCommit("a",subject);
  var notes=ChangeNotes.FromCommits(Old,New,[commit]);
  Assert.Empty(notes.Improvements);
  Assert.Empty(notes.Fixes);
  Assert.Equal(commit,Assert.Single(notes.Commits));
 }
 sealed class Handler:HttpMessageHandler {
  public bool BadManifest,Truncated;public List<string> Urls=[];
  protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage r,CancellationToken t){string url=r.RequestUri!.ToString();Urls.Add(url);Assert.Null(r.Headers.Authorization);Assert.False(r.Headers.Contains("Cookie"));object data;
   if(url.Contains("services-windows-release.json"))data=new{schemaVersion=1,platform="windows",version=BadManifest?"0.1.19":"0.1.20",sourceCommit=New,packageId="ServicesWindows",tag="v0.1.20",package=new{file="ServicesWindows-0.1.20-win-x64-full.nupkg",sha256=new string('a',64)}};
   else {int count=url.EndsWith("page=1")?100:Truncated?0:1;data=new{status="ahead",total_commits=101,commits=Enumerable.Range(0,count).Select(i=>new{sha=new string(url.EndsWith("page=1")?'a':'b',40),commit=new{message=url.EndsWith("page=1")?"feat: Inspect services":"fix: Preserve sessions"}})};}
   return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK){Content=new StringContent(System.Text.Json.JsonSerializer.Serialize(data),Encoding.UTF8,"application/json")});
  }
 }
}
