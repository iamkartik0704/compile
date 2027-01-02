import {
  siAngular, siApachekafka, siCloudflare, siDocker, siElasticsearch, siExpress, siFastapi,
  siFirebase, siGithubactions, siGo, siGrafana, siKubernetes, siMongodb, siMysql, siNextdotjs,
  siNginx, siNodedotjs, siOpentelemetry, siPostgresql, siPrometheus, siPython, siRabbitmq,
  siReact, siRedis, siSupabase, siSvelte, siTerraform, siTypescript, siVercel, siVuedotjs,
} from 'simple-icons'

const SERVER = 'M4 4h16v6H4z M4 14h16v6H4z M8 7h.01 M8 17h.01'
const CLOUD = 'M6 18a4 4 0 1 1 .4-8 6 6 0 0 1 11.4 1H19a3.5 3.5 0 1 1 0 7z'
const STORAGE = 'M4 7l2 13h12l2-13 M3 7h18 M8 7V4h8v3'
const FUNCTION = 'M14 4h-2a2 2 0 0 0-2 2l-2 12a2 2 0 0 1-2 2H4 M7 10h7 M16 14l4 4m0-4l-4 4'
const ROUTER = 'M3 12h5m8 0h5 M8 12h8 M13 9l3 3-3 3 M3 5h4v4H3z M17 15h4v4h-4z'
const KEY = 'M15.5 3a5.5 5.5 0 1 1-4.6 8.5L4 19v2h4l6.9-6.9A5.5 5.5 0 0 1 15.5 3z M17 7h.01'

const categories = {
  Frontend: [
    ['react', 'React', siReact], ['nextjs', 'Next.js', siNextdotjs], ['vue', 'Vue', siVuedotjs],
    ['svelte', 'Svelte', siSvelte], ['angular', 'Angular', siAngular],
  ],
  'Services & APIs': [
    ['nodejs', 'Node.js', siNodedotjs], ['express', 'Express', siExpress], ['typescript', 'TypeScript', siTypescript],
    ['fastapi', 'FastAPI', siFastapi], ['python', 'Python', siPython], ['go', 'Go', siGo],
    ['api', 'API service', SERVER], ['gateway', 'API gateway', ROUTER], ['auth', 'Auth service', KEY],
  ],
  'Data & messaging': [
    ['redis', 'Redis', siRedis], ['postgresql', 'PostgreSQL', siPostgresql], ['mongodb', 'MongoDB', siMongodb],
    ['mysql', 'MySQL', siMysql], ['elasticsearch', 'Elasticsearch', siElasticsearch], ['supabase', 'Supabase', siSupabase],
    ['firebase', 'Firebase', siFirebase], ['kafka', 'Apache Kafka', siApachekafka], ['rabbitmq', 'RabbitMQ', siRabbitmq],
  ],
  Infrastructure: [
    ['cloudflare', 'Cloudflare', siCloudflare], ['nginx', 'NGINX', siNginx], ['docker', 'Docker', siDocker],
    ['kubernetes', 'Kubernetes', siKubernetes], ['terraform', 'Terraform', siTerraform],
    ['github-actions', 'GitHub Actions', siGithubactions], ['vercel', 'Vercel', siVercel],
    ['aws-ec2', 'AWS EC2', SERVER], ['aws-s3', 'Amazon S3', STORAGE], ['aws-lambda', 'AWS Lambda', FUNCTION],
    ['azure-app-service', 'Azure App Service', CLOUD], ['cloud-run', 'Google Cloud Run', CLOUD],
    ['load-balancer', 'Load balancer', ROUTER],
  ],
  Observability: [
    ['grafana', 'Grafana', siGrafana], ['prometheus', 'Prometheus', siPrometheus], ['opentelemetry', 'OpenTelemetry', siOpentelemetry],
  ],
}

// Brand glyphs are from Simple Icons. Generic cloud/service glyphs are outlined SVG paths.
export const TECHNOLOGIES = Object.fromEntries(Object.entries(categories).flatMap(([category, rows]) =>
  rows.map(([id, label, glyph]) => [id, {
    id, label, category, path: typeof glyph === 'string' ? glyph : glyph.path,
    outlined: typeof glyph === 'string',
  }]),
))

export const TECHNOLOGY_GROUPS = Object.keys(categories)
