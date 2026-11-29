namespace Services.Core;
/// <summary>Publisher delivery attention augments, never replaces, observed runtime health.</summary>
public static class PublisherPolicy
{
 public static Project[] WithStatus(IEnumerable<Project> projects,PublisherStatus? status)=>projects.Select(p=>p with{PublisherAttention=(status?.Connections??[]).Where(c=>!string.IsNullOrWhiteSpace(c.ImageRepository)&&c.IntegrationHealth.StartsWith("Attention",StringComparison.Ordinal)&&p.Containers.Any(container=>string.Equals(Repository(container.Image),c.ImageRepository,StringComparison.Ordinal))).Select(c=>$"{c.Name}: {c.IntegrationHealth}").Distinct().ToArray()}).ToArray();
 static string Repository(string? image){if(image is null)return "";string value=image.Split('@')[0];int colon=value.LastIndexOf(':');if(colon>value.LastIndexOf('/'))value=value[..colon];return value;}
}
