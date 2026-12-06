using System;
using System.Collections.Generic;
using System.Text.Encodings.Web;
using System.Text.Json;

namespace System.Web.Script.Serialization {
    internal sealed class JavaScriptSerializer {
        private static readonly JsonSerializerOptions WriteOpts = new JsonSerializerOptions {
            Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping,
            IncludeFields = true,
            WriteIndented = false,
        };

        public string Serialize(object obj) {
            return JsonSerializer.Serialize(obj, WriteOpts);
        }

        public T Deserialize<T>(string input) {
            if (string.IsNullOrWhiteSpace(input)) return default(T);
            using (JsonDocument doc = JsonDocument.Parse(input)) {
                object converted = ConvertElement(doc.RootElement);
                if (converted is T typed) return typed;
                if (typeof(T) == typeof(object)) return (T)converted;
                return JsonSerializer.Deserialize<T>(input, WriteOpts);
            }
        }

        internal static object ConvertElement(JsonElement el) {
            switch (el.ValueKind) {
                case JsonValueKind.Object: {
                    var dict = new Dictionary<string, object>(StringComparer.Ordinal);
                    foreach (JsonProperty prop in el.EnumerateObject()) {
                        dict[prop.Name] = ConvertElement(prop.Value);
                    }
                    return dict;
                }
                case JsonValueKind.Array: {
                    var items = new List<object>();
                    foreach (JsonElement item in el.EnumerateArray()) {
                        items.Add(ConvertElement(item));
                    }
                    return items.ToArray();
                }
                case JsonValueKind.String:
                    return el.GetString();
                case JsonValueKind.Number:
                    if (el.TryGetInt32(out int i32)) return i32;
                    if (el.TryGetInt64(out long i64)) return i64;
                    if (el.TryGetDecimal(out decimal dec)) return dec;
                    return el.GetDouble();
                case JsonValueKind.True:
                    return true;
                case JsonValueKind.False:
                    return false;
                case JsonValueKind.Null:
                case JsonValueKind.Undefined:
                default:
                    return null;
            }
        }
    }
}
