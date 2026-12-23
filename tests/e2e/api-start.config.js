import config from './playwright.config.js'

// Диагностика только участков после раскрытия. Основной прогон всегда требует UI.
export default {
  ...config,
  testMatch: 'trip.spec.js',
  projects: config.projects.map(project => ({
    ...project,
    name: project.name + '-api-start',
    metadata: { apiStart: true },
  })),
}
