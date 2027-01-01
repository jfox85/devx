import { defineConfig } from 'vitest/config'

// Standalone vitest config. The Svelte vite-plugin's HMR hooks are not
// compatible with the vitest server lifecycle, and these tests only exercise
// plain ES modules (no component mounting), so we omit it here.
export default defineConfig({
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.test.js'],
    exclude: [
      'src/api.test.js',
      'src/pilot/*.test.js',
      'src/lib/sessionNavigation.test.js',
      'src/lib/directory.test.js',
      'src/lib/piChatTransport.test.js',
      'src/lib/sessionOrdering.test.js',
      'src/lib/sessionRoutes.test.js',
      'src/lib/snooze.test.js',
      'src/lib/undeliveredPrompt.test.js', 'src/lib/firstPromptWatch.test.js', 'src/lib/handoff.test.js', 'src/lib/guessProject.test.js',
      'src/lib/projectAsker.test.js',
      'src/lib/tidySummary.test.js',
      'src/lib/projectFilter.test.js',
      'src/lib/terminalActivity.test.js',
      'src/lib/usage/usageFormat.test.js',
      'src/lib/composer/composerStorage.test.js',
      'src/lib/composer/composerFormat.test.js',
      'src/lib/stores/sessionUiState.test.js',
      'src/lib/artifacts/artifactKinds.test.js',
      'src/lib/artifacts/artifactLinks.test.js',
      'src/lib/artifacts/libraryLinks.test.js',
    ],
  },
})
