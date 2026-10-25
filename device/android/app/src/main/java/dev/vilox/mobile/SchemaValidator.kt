package dev.vilox.mobile
import android.content.Context
import org.json.JSONArray
import org.json.JSONObject

class SchemaValidator(context: Context) {
    private val schema = JSONObject(context.assets.open("schema.json").bufferedReader().use { it.readText() })
    fun validate(name: String, value: Any?) {
        val section = if(name.startsWith("input:")) "x-input-operations" else "\$defs"
        val key = name.substringAfter("input:")
        validateNode(schema.getJSONObject(section).getJSONObject(key), value, 0)
    }
    private fun validateNode(def: JSONObject, value: Any?, depth: Int) {
        require(depth <= 64) { "protocol nesting budget" }
        if (def.has("\$ref")) {
            validateNode(schema.getJSONObject("\$defs").getJSONObject(def.getString("\$ref").substringAfterLast('/')), value, depth+1)
            return
        }
        if (def.has("const")) require(value == def.get("const")) { "protocol constant mismatch" }
        def.optJSONArray("allOf")?.let { parts ->
            for (i in 0 until parts.length()) validateNode(parts.getJSONObject(i), value, depth + 1)
        }
        def.optJSONArray("anyOf")?.let { parts ->
            require((0 until parts.length()).any { runCatching { validateNode(parts.getJSONObject(it), value, depth + 1) }.isSuccess }) { "protocol union mismatch" }
        }
        def.optJSONObject("not")?.let { require(runCatching { validateNode(it, value, depth + 1) }.isFailure) { "protocol excluded value" } }
        def.optJSONObject("if")?.let { condition ->
            val branch = if (runCatching { validateNode(condition, value, depth + 1) }.isSuccess) "then" else "else"
            def.optJSONObject(branch)?.let { validateNode(it, value, depth + 1) }
        }
        def.optJSONArray("oneOf")?.let { choices ->
            var matches=0
            for(i in 0 until choices.length()) if(runCatching{validateNode(choices.getJSONObject(i),value,depth+1)}.isSuccess) matches++
            require(matches==1) { "protocol variant mismatch" }
        }
        def.optJSONArray("required")?.let { fields ->
            require(value is JSONObject)
            for(i in 0 until fields.length()) require(value.has(fields.getString(i))) { "required field missing" }
        }
        def.optJSONArray("enum")?.let { choices -> require((0 until choices.length()).any { choices.get(it) == value }) { "unknown protocol enum" } }
        val kind = def.optString("type").ifEmpty { if (value is JSONObject && def.has("properties")) "object" else "" }
        when (kind) {
            "object" -> {
                require(value is JSONObject) { "object required" }
                if(def.has("minProperties")) require(value.length()>=def.getInt("minProperties"))
                val props=def.optJSONObject("properties") ?: JSONObject()
                for(k in value.keys()) {
                    if(props.has(k)) validateNode(props.getJSONObject(k),value.get(k),depth+1)
                    else { val additional=def.opt("additionalProperties"); require(additional!=false){"unknown field"}; if(additional is JSONObject) validateNode(additional,value.get(k),depth+1) }
                }
            }
            "array" -> {
                require(value is JSONArray)
                if(def.has("minItems")) require(value.length()>=def.getInt("minItems"))
                if(def.has("maxItems")) require(value.length()<=def.getInt("maxItems"))
                for(i in 0 until value.length()) validateNode(def.getJSONObject("items"),value.get(i),depth+1)
                if (def.optBoolean("uniqueItems")) require((0 until value.length()).map { value.get(it).toString() }.toSet().size == value.length()) { "protocol duplicate item" }
            }
            "string" -> {
                require(value is String)
                val size=value.codePointCount(0,value.length)
                if(def.has("minLength"))require(size>=def.getInt("minLength"))
                if(def.has("maxLength"))require(size<=def.getInt("maxLength"))
                if (def.has("pattern")) require(Regex(def.getString("pattern")).containsMatchIn(value)) { "protocol string pattern mismatch" }
            }
            "boolean" -> require(value is Boolean)
            "integer","number" -> {
                require(value is Number)
                val n=value.toDouble();require(n.isFinite())
                if(def.optString("type")=="integer")require(n % 1.0==0.0)
                if(def.has("minimum"))require(n>=def.getDouble("minimum"))
                if(def.has("maximum"))require(n<=def.getDouble("maximum"))
            }
        }
    }
}
