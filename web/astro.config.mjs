import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightThemeVintage from 'starlight-theme-vintage';

const siteUrl = (process.env.PUBLIC_SITE_URL || 'https://c3.tinwritescode.xyz').replace(/\/+$/, '');
const apiBaseUrl = (process.env.PUBLIC_API_URL || 'http://localhost:8080').replace(/\/+$/, '');
const scalarDocsUrl = `${apiBaseUrl}/docs`;

export default defineConfig({
  site: siteUrl,
  prefetch: {
    prefetchAll: true,
    defaultStrategy: 'viewport',
  },
  integrations: [
    starlight({
      title: 'C3 Docs',
      description:
        'Interactive learning guide for C3 — clean Go web architecture with Echo v4, Huma v2 (Scalar), echo-jwt/v4, sqlc, PostgreSQL, and safe auto-migrations.',
      plugins: [starlightThemeVintage()],
      head: [
        {
          tag: 'script',
          attrs: { type: 'speculationrules' },
          content: JSON.stringify({
            prerender: [
              {
                where: {
                  and: [
                    { href_matches: '/*' },
                    { not: { href_matches: '/404*' } },
                  ],
                },
                eagerness: 'moderate',
              },
            ],
          }),
        },
      ],
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/tinwritescode/C3',
        },
      ],
      customCss: ['./src/styles/custom.css'],
      tableOfContents: {
        minHeadingLevel: 2,
        maxHeadingLevel: 3,
      },
      sidebar: [
        {
          label: 'Getting Started',
          items: [
            { label: 'Overview', slug: 'index' },
            { label: 'Quick Start', slug: 'getting-started/quickstart' },
            { label: 'Architecture & SoC', slug: 'getting-started/architecture' },
          ],
        },
        {
          label: 'Learning Phases',
          items: [
            {
              label: 'Phase 1: Layout, Config & Logging',
              slug: 'phases/phase-1-layout-config-logging',
            },
            {
              label: 'Phase 2: Echo v4, Middleware & Shutdown',
              slug: 'phases/phase-2-echo-middleware-shutdown',
            },
            {
              label: 'Phase 3: OpenAPI 3.1, Scalar & JWT Auth',
              slug: 'phases/phase-3-openapi-scalar-jwt',
            },
            {
              label: 'Phase 4: Vertical Slices & Type-Safe sqlc',
              slug: 'phases/phase-4-vertical-slices-sqlc',
            },
            {
              label: 'Phase 5: Postgres & Safe Auto-Migrations',
              slug: 'phases/phase-5-postgres-safe-migrations',
            },
            {
              label: 'Phase 6: Testing, Linting & CI',
              slug: 'phases/phase-6-testing-linting-ci',
            },
          ],
        },
        {
          label: 'Engineering Guides',
          items: [
            { label: 'Managed Auth with Clerk', slug: 'guides/clerk-auth' },
            { label: 'Adding a New API / Service', slug: 'guides/adding-a-new-service' },
            { label: 'API Reliability & Edge Cases', slug: 'guides/api-reliability-patterns' },
            { label: 'API Response & Pagination', slug: 'guides/api-response-standards' },
            { label: 'Best Practices & GoLand', slug: 'guides/best-practices' },
            { label: 'Safe Schema Migrations', slug: 'guides/safe-migrations' },
            { label: 'API Reference (Scalar)', link: scalarDocsUrl, attrs: { target: '_blank', rel: 'noopener noreferrer' } },
          ],
        },
      ],
    }),
  ],
});
