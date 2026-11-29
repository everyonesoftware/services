namespace Services.Core;

public enum ProjectReviewState { Available, AlreadyCurrent, UnableToVerify, Blocked }

public sealed record ProjectUpdateTarget(string Service,string Reference,string Digest);

// Only the fresh review endpoint can mint a review. It belongs to one client
// and can be submitted only once, including when the acknowledgement is lost.
public sealed class ProjectUpdateReview
{
 readonly ServicesClient owner;
 int submitted;
 public string Project { get; }
 public ProjectReviewState State { get; }
 public IReadOnlyList<ProjectUpdateTarget> Targets { get; }
 public IReadOnlyList<string> RollbackServices { get; }=Array.Empty<string>();

 internal ProjectUpdateReview(ServicesClient owner,Project observed,Project? verified)
 {
  this.owner=owner;
  Project=observed.Name;
  State=ProjectReviewState.UnableToVerify;
  Targets=Array.Empty<ProjectUpdateTarget>();
  if(string.IsNullOrWhiteSpace(Project)||Project=="Standalone"||verified?.Name!=Project||
     verified.Containers is not {Length:>0} containers||containers.Any(c=>c is null||c.Project!=Project))return;
  if(verified.UpdateState is not null){State=ProjectReviewState.Blocked;return;}
  RollbackServices=Array.AsReadOnly(containers.Where(c=>c.UpdateStatus=="rollback"&&!c.UpdateAvailable)
   .Select(c=>c.Service??c.Name).Distinct(StringComparer.Ordinal).ToArray());

  var targets=new Dictionary<string,ProjectUpdateTarget>(StringComparer.Ordinal);
  foreach(var c in containers)
  {
   if(c.State=="running"&&c.UpdateStatus is ("checking" or "error"))return;
   if(!c.UpdateAvailable&&c.UpdateStatus!="available")continue;
   if(!IsEligibleRunning(c)||!c.UpdateAvailable||c.UpdateStatus!="available"||string.IsNullOrWhiteSpace(c.Service)||c.Service.Length>255||
      string.IsNullOrWhiteSpace(c.Image)||!IsDigest(c.CurrentDigest)||!IsDigest(c.ProposedDigest)||
      c.CurrentDigest==c.ProposedDigest)return;
   var target=new ProjectUpdateTarget(c.Service,c.Image,c.ProposedDigest!);
   if(targets.TryGetValue(c.Service,out var existing)&&existing!=target)return;
   targets[c.Service]=target;
  }
  // An offer for one replica does not authorize updating the whole service.
  foreach(var c in containers)
  {
   if(c.State!="running"||c.Service is null||!targets.TryGetValue(c.Service,out var target))continue;
   if(!IsEligibleRunning(c)||c.Image!=target.Reference||
      !(c.UpdateStatus=="current"&&c.CurrentDigest==target.Digest||
        c.UpdateAvailable&&c.UpdateStatus=="available"&&c.ProposedDigest==target.Digest))return;
  }
  if(targets.Count is >0 and <=128&&verified.UpdateAvailable)
  {
   State=ProjectReviewState.Available;
   Targets=Array.AsReadOnly(targets.Values.ToArray());
  }
  else if(!verified.UpdateAvailable&&targets.Count==0&&ImagesCurrent(observed,containers))
   State=ProjectReviewState.AlreadyCurrent;
 }

 static bool ImagesCurrent(Project observed,Container[] containers)
 {
  var fresh=containers.Where(IsEligibleRunning).ToArray();
  if(fresh.Length==0||fresh.Any(c=>string.IsNullOrWhiteSpace(c.Service)||string.IsNullOrWhiteSpace(c.Image)||
     c.UpdateStatus!="current"||!IsDigest(c.CurrentDigest)))return false;
  var identities=fresh.Select(c=>(c.Service,c.Image)).ToHashSet();
  var offered=observed.Containers?.Where(c=>c is not null&&c.UpdateAvailable&&c.UpdateStatus!="rollback").ToArray();
  return offered is {Length:>0}&&offered.All(c=>c.Project==observed.Name&&identities.Contains((c.Service,c.Image)));
 }

 static bool IsEligibleRunning(Container c)=>c.State=="running"&&c.MonitorStatus!="missing"&&!c.OneShot;

 static bool IsDigest(string? value)=>value is {Length:71}&&value.StartsWith("sha256:",StringComparison.Ordinal)&&
  value[7..].All(c=>c is >= '0' and <= '9' or >= 'a' and <= 'f');

 internal bool TrySubmit(ServicesClient client)=>ReferenceEquals(owner,client)&&Targets.Count>0&&
  Interlocked.Exchange(ref submitted,1)==0;
}