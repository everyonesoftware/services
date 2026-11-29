namespace Services.Core;
public static class ProjectPolicy
{
 public static Project[] WithOperations(Project[] projects,Operation[] operations)=>projects.Select(p=>p with{UpdateState=operations.Any(o=>o.Project==p.Name&&o.State=="running")?"running":operations.Any(o=>o.Project==p.Name&&o.State=="queued")?"queued":null}).ToArray();
 public static string Summary(Project[] projects)=>projects.Any(p=>p.NeedsAttention)?"Projects need attention":projects.Length==0?"No containers observed":projects.Any(p=>p.Status=="running")?"Running · health unverified":"All containers healthy";
}
