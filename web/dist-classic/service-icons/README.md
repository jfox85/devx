# Service favicons

Bundled originals from product source repositories or official favicon endpoints:

- ToneClone: toneclone/marketing/app/favicon.ico
- MyStoryMates: mystorymates/frontend/public/favicon.png
- CroutonCreations: croutoncreations/public/favicon.ico
- Nibit: nibit/web/public/favicon.svg
- Agent Library: agent-library/src/web/brand/app-icon-192.png
- GitHub: https://github.githubassets.com/favicons/favicon-dark.svg (official dark-theme favicon, retrieved 2026-11-28; stored as github.svg)

Keep these originals unmodified. Known-service links load these local assets;
unknown-service icons use the anonymous browser favicon request/fallback policy
in chatLinks.js and ChatView.svelte.
