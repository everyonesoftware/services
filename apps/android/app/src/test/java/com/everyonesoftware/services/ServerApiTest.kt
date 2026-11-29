package com.everyonesoftware.services

import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.*
import org.junit.Test

class ServerApiTest {
 @Test fun rejectsUnsafeOrigins() {
  listOf("http://example.com", "https://user:pass@example.com", "https://example.com/path", "https://example.com?x=1").forEach { value ->
   assertThrows(IllegalArgumentException::class.java) { ServerApi(value) }
  }
 }
 @Test fun loginUsesExactOriginAndSessionWithoutRedirecting() = runBlocking {
  MockWebServer().use { server ->
   server.enqueue(MockResponse().setHeader("Set-Cookie", "services_session=secret; Path=/; HttpOnly").setBody("{\"user\":{\"id\":\"a\",\"username\":\"dan\",\"role\":\"admin\"}}"))
   server.enqueue(MockResponse().setBody("{\"projects\":[]}"))
   val api = ServerApi(server.url("/").toString().trimEnd('/'))
   api.login("dan", "not-persisted")
   api.projects()
   val login = server.takeRequest(); assertEquals(server.url("/").toString().trimEnd('/'), login.getHeader("Origin"))
   assertEquals("services_session=secret", server.takeRequest().getHeader("Cookie"))
   assertFalse(api.http.followRedirects)
  }
 }
}
