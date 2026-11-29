package com.everyonesoftware.services

fun monitorPublisherAttention(snapshot: Snapshot?, filter: String, query: String): List<Publisher> =
 if (filter == "Updates") emptyList() else snapshot?.publishers?.connections.orEmpty().filter {
  it.attention && (it.repository.fullName.contains(query,true) || it.imageRepository.contains(query,true))
 }

fun monitorConnection(monitor: Monitor?, requestError: Boolean, now: Long = System.currentTimeMillis()): String {
 if(monitor==null) return if(requestError) "disconnected" else "connecting"
 if(!monitor.connected) return "disconnected"
 val checked = runCatching { java.time.Instant.parse(monitor.lastChecked).toEpochMilli() }.getOrNull()
 return if(requestError || monitor.error!=null || checked==null || now-checked>45_000 || checked-now>45_000) "stale" else "connected"
}
internal fun projectUpdateIdle(project: Project, operations: List<Operation>) = isComposeProject(project.name) &&
 project.updateState.isBlank() && operations.none { it.project == project.name && it.state in setOf("queued", "running") }
fun canReviewProject(project: Project,operations: List<Operation>) = projectUpdateIdle(project, operations) &&
 project.updateAvailable && project.containers.any { it.updateAvailable }
fun projectNeedsAttention(project: Project): Boolean = project.containers.any { container ->
 val status = container.monitorStatus.ifBlank { if(container.state!="running") "unhealthy" else container.health.ifBlank { "running-unverified" } }
 val snoozed = status=="missing" && runCatching { java.time.Instant.parse(container.monitorSnoozedUntil).toEpochMilli()>System.currentTimeMillis() }.getOrDefault(false)
 !snoozed && status !in setOf("healthy","completed","running","running-unverified")
}
