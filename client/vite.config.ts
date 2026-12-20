import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import path from "path"

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), 'VITE_')
  const rawSiteUrl = (process.env.VITE_PUBLIC_SITE_URL || env.VITE_PUBLIC_SITE_URL || 'https://loadtest.example.com').trim()
  const siteUrl = rawSiteUrl.replace(/\/+$/, '')

  return {
    plugins: [
      react(),
      {
        name: 'inject-public-site-url',
        transformIndexHtml(html) {
          return html.replaceAll('__PUBLIC_SITE_URL__', siteUrl)
        },
      },
    ],
    resolve: {
      alias: {
        "@": path.resolve(__dirname, "./src"),
      },
    },
  }
})
