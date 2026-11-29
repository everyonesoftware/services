using System.Text.Json;
using System.Text.Json.Serialization;
namespace Services.Core;
public sealed class OptionalTimestampConverter:JsonConverter<DateTimeOffset?>
{
 public override DateTimeOffset? Read(ref Utf8JsonReader reader,Type typeToConvert,JsonSerializerOptions options){if(reader.TokenType==JsonTokenType.Null)return null;string? value=reader.GetString();if(string.IsNullOrEmpty(value))return null;return DateTimeOffset.TryParse(value,System.Globalization.CultureInfo.InvariantCulture,System.Globalization.DateTimeStyles.RoundtripKind,out var parsed)?parsed:throw new JsonException("Invalid observation timestamp.");}
 public override void Write(Utf8JsonWriter writer,DateTimeOffset? value,JsonSerializerOptions options){if(value is {} timestamp)writer.WriteStringValue(timestamp);else writer.WriteNullValue();}
}
