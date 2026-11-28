import type { Container, Project } from './types.ts'

export type ImageChangeTarget = { project: string; id: string; service: string; reference: string; runningImageId: string; localImageId?: string; trigger: HTMLButtonElement }

export function canChangeImage(project: Project, container: Container): container is Container & { service: string; image: string; imageId: string } {
  return container.imageChangeAvailable === true && project.name !== 'Standalone' && !!(container.id && container.service && container.image && container.imageId)
}