package com.everyonesoftware.services

import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestCoroutineScheduler
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.*
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

class ServerApiTest {
 private val current = "sha256:" + "a".repeat(64)
 private val offered = "sha256:" + "b".repeat(64)
 private fun image(id: String, digest: String = offered, reference: String = "ghcr.io/example/web:stable", service: String = "web") =
  """{"id":"$id","name":"$id","state":"running","service":"$service","project":"demo","image":"$reference","currentDigest":"$current","proposedDigest":"$digest","updateStatus":"available","updateAvailable":true}"""
 private fun review(vararg containers: String) = MockResponse().setBody(
  """{"project":{"name":"demo","status":"running","updateAvailable":true,"containers":[${containers.joinToString(",")}]}}""")
 private fun initialOffer() = ProjectUpdateOffer(Project("demo", "running", listOf(
  Container("cached", "web", "running", service = "web", image = "ghcr.io/example/web:stable", project = "demo", updateAvailable = true),
 ), updateAvailable = true))
 private fun target(service: String, reference: String = "ghcr.io/example/$service:stable", digest: String = offered) =
  """{"service":"$service","reference":"$reference","digest":"$digest"}"""
 private fun acknowledgement(targets: String? = null) = MockResponse().setResponseCode(202).setBody(
  """{"id":"job","project":"demo","action":"update project","state":"queued","messages":[]${targets?.let { ",\"updateTargets\":$it" }.orEmpty()}}""")

 @Test fun freshReviewsCannotDeclareAReplacementOrMissingOfferCurrentOrReady() = runBlocking {
  MockWebServer().use { server ->
   val client = ServerApi(server.url("/").toString())
   val initial = initialOffer()
   fun currentImage(service: String, reference: String) =
    """{"id":"fresh","name":"fresh","state":"running","service":"$service","project":"demo","image":"$reference","currentDigest":"$current","updateStatus":"current"}"""
   fun currentResponse(service: String, reference: String) = MockResponse().setBody(
    """{"project":{"name":"demo","status":"running","containers":[${currentImage(service, reference)}]}}""")
   server.enqueue(MockResponse().setResponseCode(502))
   assertEquals(ProjectReviewState.Unverifiable, client.reviewProjectUpdate(initial).state)
   for (response in listOf(MockResponse().setResponseCode(404), currentResponse("other", "ghcr.io/example/web:stable"),
     currentResponse("web", "ghcr.io/example/web:replacement"), review(image("replacement", reference = "ghcr.io/example/web:replacement")))) {
    server.enqueue(response)
    val result = client.reviewProjectUpdate(initial)
    assertEquals(ProjectReviewState.Stale, result.state)
    assertTrue(runCatching { client.update(result) }.isFailure)
   }
   server.enqueue(currentResponse("web", "ghcr.io/example/web:stable"))
   assertEquals(ProjectReviewState.AlreadyCurrent, client.reviewProjectUpdate(initial).state)
   assertEquals(6, server.requestCount)
   repeat(6) { assertEquals("/api/projects/demo/update-review", server.takeRequest().path) }
  }
 }

 @Test fun reviewAndLog401RevokeEvenWhenCancelledBeforeResponseResumes() = runBlocking {
  MockWebServer().use { server ->
   for (read in listOf<suspend (ServerApi) -> Unit>({ it.reviewProjectUpdate(initialOffer()) }, { it.logs("demo", null) })) {
    server.enqueue(MockResponse().setResponseCode(401))
    val scheduler = TestCoroutineScheduler()
    val client = ServerApi(server.url("/").toString(), listOf("services_session=fixture; Path=/"), StandardTestDispatcher(scheduler))
    val callbackFinished = CountDownLatch(1)
    val revocations = AtomicInteger()
    client.http.dispatcher.idleCallback = Runnable { callbackFinished.countDown() }
    client.onUnauthorized = { revocations.incrementAndGet() }
    val job = launch(start = CoroutineStart.UNDISPATCHED) { read(client); fail("Cancelled read returned") }
    try {
     scheduler.runCurrent()
     assertTrue("Response callback did not finish", callbackFinished.await(5, TimeUnit.SECONDS))
     // The response has reached onResponse, but its coroutine handoff is still queued.
     job.cancel()
     assertTrue(client.cookies.export().isEmpty())
     assertEquals(1, revocations.get())
    } finally {
     job.cancel()
     scheduler.runCurrent()
     job.cancelAndJoin()
    }
   }
  }
 }

 @Test fun refreshReadQueuedBehindUnauthorizedResponseDoesNotReachServer() = runBlocking {
  MockWebServer().use { server ->
   val release401 = CountDownLatch(1)
   server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
    override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse =
     if (request.path == "/api/projects" && release401.await(5, TimeUnit.SECONDS)) MockResponse().setResponseCode(401)
     else MockResponse().setBody("""{"operations":[]}""")
   }
   val scheduler = TestCoroutineScheduler()
   val client = ServerApi(server.url("/").toString(), listOf("services_session=fixture; Path=/"), StandardTestDispatcher(scheduler))
   val idle = CountDownLatch(1)
   client.http.dispatcher.apply {
    maxRequestsPerHost = 1
    idleCallback = Runnable { idle.countDown() }
   }
   val trigger = launch(start = CoroutineStart.UNDISPATCHED) { runCatching { client.projects() } }
   val queued = launch(start = CoroutineStart.UNDISPATCHED) { runCatching { client.operations() } }
   try {
    scheduler.runCurrent()
    val first = server.takeRequest(5, TimeUnit.SECONDS)
    assertEquals("/api/projects", first?.path)
    assertEquals("services_session=fixture", first?.getHeader("Cookie"))
    assertEquals(1, client.http.dispatcher.queuedCallsCount())
    release401.countDown()
    // The dispatcher can promote the queued read before Main handles revocation.
    assertTrue("Transport did not drain", idle.await(5, TimeUnit.SECONDS))
    assertTrue(client.cookies.export().isEmpty())
    val later = server.takeRequest(0, TimeUnit.SECONDS)
    assertNull("Queued request reached the server: ${later?.path}", later)
   } finally {
    release401.countDown()
    trigger.cancel(); queued.cancel()
    scheduler.runCurrent()
    trigger.join(); queued.join()
   }
  }
 }

 @Test fun revokedClientCannotSendAnotherReadOrMutation() = runBlocking {
  MockWebServer().use { server ->
   server.enqueue(MockResponse().setResponseCode(401))
   server.enqueue(MockResponse().setResponseCode(401))
   server.enqueue(MockResponse().setResponseCode(401))
   val client = ServerApi(server.url("/").toString(), listOf("services_session=fixture; Path=/"))
   assertEquals(401, (runCatching { client.projects() }.exceptionOrNull() as? ApiFailure)?.status)
   assertEquals(401, (runCatching { client.operations() }.exceptionOrNull() as? ApiFailure)?.status)
   assertEquals(401, (runCatching { client.request("/api/updates/check", mutation = true) }.exceptionOrNull() as? ApiFailure)?.status)
   assertEquals("Only the request that received the 401 may reach the server", 1, server.requestCount)
  }
 }

 @Test fun reviewedReplicasSubmitOneExactTargetOnce() { runBlocking {
  MockWebServer().use { server ->
   server.enqueue(review(image("one"), image("two")))
   server.enqueue(acknowledgement("[${target("web")}]"))
   val api = ServerApi(server.url("/").toString(), listOf("services_session=fixture; Path=/"))
   val review = api.reviewProjectUpdate(initialOffer())
   assertEquals(1, server.requestCount)
   assertEquals("job", api.update(review).id)
   val read = server.takeRequest(); val write = server.takeRequest()
   assertEquals("POST", read.method); assertEquals("/api/projects/demo/update-review", read.path)
   assertEquals("POST", write.method); assertEquals("/api/projects/demo/update", write.path)
   assertEquals(server.url("/").toString().trimEnd('/'), read.getHeader("Origin"))
   assertEquals("services_session=fixture", write.getHeader("Cookie"))
   assertFalse(write.getHeader("Idempotency-Key").isNullOrBlank())
   assertEquals("""{"targets":[{"service":"web","reference":"ghcr.io/example/web:stable","digest":"$offered"}]}""", write.body.readUtf8())
   assertTrue(runCatching { api.update(review) }.isFailure)
   assertEquals(2, server.requestCount)
  }
 } }

 @Test fun acknowledgementAcceptsTheExactTargetsInAnyOrder() = runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   server.enqueue(review(image("one"), image("two", reference = "ghcr.io/example/worker:stable", service = "worker")))
   val review = api.reviewProjectUpdate(initialOffer())
   assertEquals(listOf("web", "worker"), review.targets.map { it.service })
   server.enqueue(acknowledgement("[${target("worker")},${target("web")}]"))
   assertEquals("job", api.update(review).id)
   assertEquals(2, server.requestCount)
  }
 }

 @Test fun ambiguousTargetAcknowledgementsAreUnconfirmedAndNeverReplayed() = runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   val web = target("web")
   val worker = target("worker")
   val invalid = mapOf(
    "omitted" to null,
    "null" to "null",
    "missing" to "[$web]",
    "duplicate" to "[$web,$worker,$web]",
    "extra" to "[$web,$worker,${target("other")}]",
    "wrong service" to "[$web,${target("other", reference = "ghcr.io/example/worker:stable")}]",
    "wrong reference" to "[$web,${target("worker", reference = "ghcr.io/example/worker:other")}]",
    "wrong digest" to "[$web,${target("worker", digest = current)}]",
   )
   for ((label, targets) in invalid) {
    server.enqueue(review(image("one"), image("two", reference = "ghcr.io/example/worker:stable", service = "worker")))
    val review = api.reviewProjectUpdate(initialOffer())
    assertEquals("/api/projects/demo/update-review", server.takeRequest().path)
    server.enqueue(acknowledgement(targets))
    assertTrue(label, runCatching { api.update(review) }.exceptionOrNull() is UnconfirmedProjectUpdate)
    assertEquals("/api/projects/demo/update", server.takeRequest().path)
    assertTrue(runCatching { api.update(review) }.isFailure)
   }
   assertEquals(2 * invalid.size, server.requestCount)
  }
 }

 @Test fun activityStillReadsHistoricalOperationsWithoutTargets() = runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   server.enqueue(MockResponse().setBody("""{"operations":[{"id":"historical","project":"demo","action":"update project","state":"complete","messages":[]}]}"""))
   assertEquals("historical", api.operations().single().id)
  }
 }

 @Test fun conflictingMalformedAndPinnedOffersNeverSubmit() { runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   for (response in listOf(review(image("one"), image("two", "sha256:" + "c".repeat(64))),
     review(image("one", "sha256:short")), review(image("one", reference = "ghcr.io/example/web@$offered")))) {
    server.enqueue(response)
    val review = api.reviewProjectUpdate(initialOffer())
    assertEquals(ProjectReviewState.Unverifiable, review.state)
    assertTrue(runCatching { api.update(review) }.isFailure)
   }
   assertEquals(3, server.requestCount)
  }
 } }

 @Test fun olderServerAndRegistryFailureCannotFallBackToUpdate() { runBlocking {
  MockWebServer().use { server ->
   val api = ServerApi(server.url("/").toString())
   for (status in listOf(405, 502)) {
    server.enqueue(MockResponse().setResponseCode(status))
    val review = api.reviewProjectUpdate(initialOffer())
    assertEquals(ProjectReviewState.Unverifiable, review.state)
    assertTrue(runCatching { api.update(review) }.isFailure)
    assertEquals("/api/projects/demo/update-review", server.takeRequest().path)
   }
   assertEquals(2, server.requestCount)
  }
 } }

 @Test fun lostOrAmbiguousAcknowledgementNeverReplaysTheMutation() { runBlocking {
  MockWebServer().use { server ->
   val owner = ServerApi(server.url("/").toString())
   val replacement = ServerApi(server.url("/").toString())
   for (failure in listOf(MockResponse().setResponseCode(503).setHeader("Retry-After", "0"),
     MockResponse().setSocketPolicy(okhttp3.mockwebserver.SocketPolicy.DISCONNECT_AFTER_REQUEST),
     MockResponse().setResponseCode(202).setBody("{}"))) {
    server.enqueue(review(image("one")))
    val review = owner.reviewProjectUpdate(initialOffer())
    assertEquals("/api/projects/demo/update-review", server.takeRequest().path)
    assertTrue(runCatching { replacement.update(review) }.isFailure)
    server.enqueue(failure)
    assertTrue(runCatching { owner.update(review) }.exceptionOrNull() is UnconfirmedProjectUpdate)
    assertEquals("/api/projects/demo/update", server.takeRequest().path)
    assertTrue(runCatching { owner.update(review) }.isFailure)
   }
   assertEquals(6, server.requestCount)
  }
 } }

 @Test fun liveProjectGuardsIgnoreCachedDigestsButRejectMembershipAndOperations() { runBlocking {
  MockWebServer().use { server ->
   server.enqueue(review(image("one")))
   val review = ServerApi(server.url("/").toString()).reviewProjectUpdate(initialOffer())
   val project = review.project!!
   val cached = project.copy(containers = listOf(project.containers.single().copy(proposedDigest = "")))
   assertTrue(review.matchesLiveProject(cached, emptyList()))
   assertFalse(review.matchesLiveProject(cached, listOf(Operation("op", "demo", "restart", "running", emptyList()))))
   assertFalse(review.matchesLiveProject(cached.copy(containers = listOf(cached.containers.single().copy(id = "replacement"))), emptyList()))
   assertEquals(1, server.requestCount)
  }
 } }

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
