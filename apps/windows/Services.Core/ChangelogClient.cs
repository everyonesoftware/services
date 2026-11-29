using System.Text.Json;
using System.Text.RegularExpressions;
namespace Services.Core;
public sealed record ChangeCommit(string Sha,string Subject);
public sealed record ChangeNotes(string From,string To,IReadOnlyList<ChangeCommit> Commits,IReadOnlyList<string> Improvements,IReadOnlyList<string> Fixes)
{
 public static ChangeNotes FromCommits(string from,string to,IReadOnlyList<ChangeCommit> commits)
 {
  var improvements=new List<string>();
  var fixes=new List<string>();
  foreach(var commit in commits)
  {
   string subject=Regex.Replace(commit.Subject.Split('\n')[0],@"^\[verified\]\s*","",RegexOptions.IgnoreCase);
   // Shared/unknown build and chore scopes may affect Windows: omit only
   // documentation, CI and scopes explicitly belonging to another client.
   if(Regex.IsMatch(subject,@"^(docs|ci)\b",RegexOptions.IgnoreCase)||
      Regex.IsMatch(subject,@"^\w+\((android|web)\)!?:",RegexOptions.IgnoreCase))continue;
   bool fix=Regex.IsMatch(subject,@"^fix(?:\([^)]*\))?!?:",RegexOptions.IgnoreCase);
   subject=Regex.Replace(subject,@"^\w+(?:\([^)]*\))?!?:\s*","");
   if(subject.Length>0)subject=char.ToUpperInvariant(subject[0])+subject[1..];
   (fix?fixes:improvements).Add(subject);
  }
  return new(from,to,commits,improvements,fixes);
 }
}
/// <summary>Independent, unauthenticated GitHub transport. Never receives Services cookies or passwords.</summary>
public sealed class ChangelogClient(HttpClient http)
{
 static bool Sha(string? value)=>value is not null&&Regex.IsMatch(value,"^[a-f0-9]{40}$");
 async Task<JsonDocument> Get(string url,CancellationToken token){using var request=new HttpRequestMessage(HttpMethod.Get,url);request.Headers.UserAgent.ParseAdd("Services-Windows/1.0");using var response=await http.SendAsync(request,token);response.EnsureSuccessStatusCode();if(response.Content.Headers.ContentLength>8*1024*1024)throw new InvalidDataException("Change history too large.");return JsonDocument.Parse(await response.Content.ReadAsStringAsync(token));}
 public async Task<ChangeNotes> LoadAsync(string installedSource,Version offered,CancellationToken token){if(!Sha(installedSource)||offered.Major!=0||offered.Minor!=1||offered.Build is <1 or >65534)throw new InvalidDataException("Installed source identity unavailable.");using var deadline=CancellationTokenSource.CreateLinkedTokenSource(token);deadline.CancelAfter(TimeSpan.FromSeconds(45));token=deadline.Token;
  using var manifest=await Get($"https://github.com/everyonesoftware/services/releases/download/v{offered}/services-windows-release.json",token);var m=manifest.RootElement;string? target=m.GetProperty("sourceCommit").GetString();
  if(m.GetProperty("schemaVersion").GetInt32()!=1||m.GetProperty("platform").GetString()!="windows"||m.GetProperty("version").GetString()!=offered.ToString()||m.GetProperty("packageId").GetString()!="ServicesWindows"||m.GetProperty("tag").GetString()!=$"v{offered}"||!Sha(target)||m.GetProperty("package").GetProperty("file").GetString()!=$"ServicesWindows-{offered}-win-x64-full.nupkg"||!Regex.IsMatch(m.GetProperty("package").GetProperty("sha256").GetString()??"","^[a-fA-F0-9]{64}$"))throw new InvalidDataException("Offered source identity unavailable.");
  var commits=new List<ChangeCommit>();int total=-1;
  for(int page=1;page<=100;page++){using var document=await Get($"https://api.github.com/repos/everyonesoftware/services/compare/{installedSource}...{target}?per_page=100&page={page}",token);var root=document.RootElement;int expected=root.GetProperty("total_commits").GetInt32();if(expected>10000||expected<0||total!=-1&&total!=expected||root.GetProperty("status").GetString() is not("ahead"or"identical"))throw new InvalidDataException("Incomplete source history.");total=expected;var list=root.GetProperty("commits");foreach(var c in list.EnumerateArray())commits.Add(new(c.GetProperty("sha").GetString()!,c.GetProperty("commit").GetProperty("message").GetString()!));if(commits.Count==total)return ChangeNotes.FromCommits(installedSource,target!,commits);if(list.GetArrayLength()<100||commits.Count>total)throw new InvalidDataException("Incomplete source history.");}
  throw new InvalidDataException("Source history exceeded safe paging limit.");
 }
}
