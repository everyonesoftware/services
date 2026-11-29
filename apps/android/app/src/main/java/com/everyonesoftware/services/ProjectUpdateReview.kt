package com.everyonesoftware.services

import kotlinx.serialization.Serializable
import java.io.IOException
import java.util.Collections
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean

@Serializable internal data class ProjectReviewResponse(val project: Project)
@Serializable data class ProjectUpdateTarget(val service: String, val reference: String, val digest: String)
@Serializable internal data class ProjectUpdateRequest(val targets: List<ProjectUpdateTarget>)

enum class ProjectReviewState { Ready, AlreadyCurrent, Stale, Rollback, Unverifiable, Blocked }

internal class ProjectUpdateOffer(project: Project) {
 val projectName = project.name
 private val images = project.containers.filter { it.updateAvailable && it.updateStatus != "rollback" }
  .map { it.service to it.image }.toSet()

 fun isLive(project: Project): Boolean {
  if (project.name != projectName || images.isEmpty() || images.any { (service, reference) -> service.isBlank() || reference.isBlank() }) return false
  val running = project.containers.filter { it.state == "running" && it.project == projectName }
   .map { it.service to it.image }.toSet()
  return running.containsAll(images)
 }
}

/** A one-use offer for the server session that fetched it. Never generated from Monitor's cache. */
class ProjectUpdateReview internal constructor(
 private val owner: ServerApi,
 private val offer: ProjectUpdateOffer,
 internal val project: Project?,
 val failure: String? = null,
 projectMissing: Boolean = false,
) {
 val projectName = offer.projectName
 private val consumed = AtomicBoolean()
 private val key = UUID.randomUUID().toString()
 private val reviewedTargets = project?.let { targetsFor(projectName, it) }
 val rollbackServices: List<String> = project?.takeIf { it.name == projectName }?.containers.orEmpty()
  .filter { it.project == projectName && it.updateStatus == "rollback" && !it.updateAvailable }
  .map { it.service.ifBlank { it.name } }.distinct()
 val state = when {
  projectMissing || (project?.name == projectName && project.containers.isEmpty()) -> ProjectReviewState.Stale
  reviewedTargets == null -> ProjectReviewState.Unverifiable
  !offer.isLive(project!!) -> ProjectReviewState.Stale
  project.updateState.isNotBlank() -> ProjectReviewState.Blocked
  reviewedTargets.isNotEmpty() -> ProjectReviewState.Ready
  rollbackServices.isNotEmpty() -> ProjectReviewState.Rollback
  project.containers.filter { it.state == "running" }.let { running ->
   running.isNotEmpty() && running.all { it.service.isNotBlank() && it.image.isNotBlank() &&
    it.updateStatus == "current" && digestPattern.matches(it.currentDigest) }
  } -> ProjectReviewState.AlreadyCurrent
  else -> ProjectReviewState.Unverifiable
 }
 val targets: List<ProjectUpdateTarget> = if (state == ProjectReviewState.Ready) Collections.unmodifiableList(reviewedTargets!!) else emptyList()

 internal fun consume(client: ServerApi): String {
  check(owner === client && state == ProjectReviewState.Ready && consumed.compareAndSet(false, true)) {
   "A fresh project update review is required."
  }
  return key
 }

 // Guard reviewed service membership, not cached update verdicts. The worker checks the exact digests.
 internal fun matchesLiveProject(latest: Project?, operations: List<Operation>): Boolean {
  if (latest == null || !offer.isLive(latest) || !projectUpdateIdle(latest, operations) || targets.isEmpty()) return false
  return targets.all { target ->
   fun members(p: Project) = p.containers.filter { it.state == "running" && it.service == target.service }
    .map { Triple(it.id, it.project, it.image) }.sortedBy { it.first }
   members(project!!) == members(latest)
  }
 }
}

internal class UnconfirmedProjectUpdate(cause: Throwable) : IOException(
 "Update acceptance is unconfirmed. Inspect Activity before trying again.", cause,
)

private val digestPattern = Regex("sha256:[0-9a-f]{64}")
private val projectNamePattern = Regex("[a-z0-9][a-z0-9_-]*")
internal fun isComposeProject(name: String) = projectNamePattern.matches(name)
private val tagPattern = Regex("[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}")
private val repositoryPart = Regex("[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?")
private val supportedRegistries = setOf("docker.io", "index.docker.io", "registry-1.docker.io", "ghcr.io")

private fun mutableReference(reference: String): Boolean {
 // Match the review protocol's public mutable tags, including Docker Hub's implicit tag/registry.
 if (reference.isBlank() || reference != reference.trim() || '@' in reference || reference.startsWith("sha256:")) return false
 val tagIndex = reference.lastIndexOf(':').takeIf { it > reference.lastIndexOf('/') }
 if (tagIndex != null && !tagPattern.matches(reference.substring(tagIndex + 1))) return false
 val parts = (if (tagIndex == null) reference else reference.substring(0, tagIndex)).split('/')
 val first = parts.first()
 val hasRegistry = '.' in first || ':' in first || first == "localhost"
 val repo = if (hasRegistry) parts.drop(1) else parts
 return (!hasRegistry || first.lowercase() in supportedRegistries) && repo.isNotEmpty() && repo.all(repositoryPart::matches)
}

private fun targetsFor(name: String, project: Project): List<ProjectUpdateTarget>? {
 if (project.name != name || !isComposeProject(name) || project.containers.isEmpty() ||
     project.containers.any { it.project != name || it.id.isBlank() } ||
     project.containers.distinctBy { it.id }.size != project.containers.size) return null
 val targets = linkedMapOf<String, ProjectUpdateTarget>()
 for (container in project.containers) {
  if (!container.updateAvailable && container.updateStatus != "available") continue
  if (!container.updateAvailable || container.updateStatus != "available" || container.state != "running" ||
      container.service.isBlank() || container.service.toByteArray().size > 255 || !mutableReference(container.image) ||
      !digestPattern.matches(container.currentDigest) || !digestPattern.matches(container.proposedDigest) ||
      container.currentDigest == container.proposedDigest) return null
  val target = ProjectUpdateTarget(container.service, container.image, container.proposedDigest)
  val previous = targets.put(target.service, target)
  if (previous != null && previous != target) return null
 }
 if (targets.size > 128 || project.updateAvailable != targets.isNotEmpty()) return null
 // Every running replica of an offered service must agree on the configured tag and its target.
 if (project.containers.any { c -> c.state == "running" && targets[c.service]?.let { target ->
   c.image != target.reference || (c.updateStatus != "available" &&
    !(c.updateStatus == "current" && c.currentDigest == target.digest))
  } == true }) return null
 return targets.values.toList()
}
