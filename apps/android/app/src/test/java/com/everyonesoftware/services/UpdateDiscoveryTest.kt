package com.everyonesoftware.services

import kotlinx.coroutines.runBlocking
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.ResponseBody.Companion.toResponseBody
import org.junit.Assert.*
import org.junit.Test

class UpdateDiscoveryTest {
 private val manifest = ReleaseManifest(1,"android","0.1.12",12,"a".repeat(40),"com.everyonesoftware.services","services-android-0.1.12.apk","b".repeat(64),"c".repeat(64),"v0.1.12")
 private fun release(tag: String = "v0.1.12") = """{"tag_name":"$tag","draft":false,"prerelease":false,"assets":[{"name":"services-android-release.json"},{"name":"services-android-0.1.12.apk"},{"name":"services-android-0.1.12.apk.sha256"}]}"""
 private fun updates(releases: String, paths: MutableList<String>) = GithubUpdates(OkHttpClient.Builder().addInterceptor { chain ->
  val request = chain.request(); paths += request.url.toString()
  assertNull(request.header("Cookie")); assertNull(request.header("Authorization"))
  val body = if(request.url.host == "api.github.com") releases else kotlinx.serialization.json.Json.encodeToString(ReleaseManifest.serializer(),manifest)
  Response.Builder().request(request).protocol(Protocol.HTTP_1_1).code(200).message("OK").body(body.toResponseBody("application/json".toMediaType())).build()
 }.build())
 @Test fun selectsAndroidIndependentlyOfNewerWindowsRelease() = runBlocking {
  val paths = mutableListOf<String>()
  val client = updates("""[{"tag_name":"v0.1.13","draft":false,"prerelease":false,"assets":[]},${release()}]""",paths)
  assertEquals(manifest,client.latest(10))
  assertEquals("https://api.github.com/repos/everyonesoftware/services/releases?per_page=100&page=1",paths.first())
  assertFalse(paths.last().contains("?"))
 }
}
