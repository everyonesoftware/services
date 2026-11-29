namespace Services.Core;
public sealed class LogBuffer(int maxLines=10000,int maxChars=8*1024*1024)
{
 public IReadOnlyList<LogEntry> Entries {get;private set;}=[];
 public bool Trimmed {get;private set;}
 public void Clear(){Entries=[];Trimmed=false;}
 public void Merge(IEnumerable<LogEntry> incoming,bool older){var combined=(older?incoming.Concat(Entries):Entries.Concat(incoming)).DistinctBy(e=>e.Id).ToArray();IEnumerable<LogEntry> ordered=older?combined:combined.Reverse();var keep=new List<LogEntry>();long size=0;foreach(var entry in ordered){size+=entry.Size;if(keep.Count>=maxLines||size>maxChars)break;keep.Add(entry);}if(!older)keep.Reverse();Trimmed|=keep.Count<combined.Length;Entries=keep;}
}
