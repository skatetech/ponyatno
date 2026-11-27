import { Bot, FileSearch, ListChecks, Plug, ScrollText, ShieldCheck, type LucideIcon } from 'lucide-react'
import { Link } from 'react-router'
import { useAuthStore } from '@/features/auth/store'
import { ApiBanner } from '@/layouts/api-banner'
import { brand } from '@/shared/config/brand'
import { Button } from '@/shared/ui/button'
import { Card, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'

const features: { icon: LucideIcon; title: string; text: string }[] = [
  {
    icon: ShieldCheck,
    title: 'Auth и права',
    text: 'JWT + ротация refresh-токена, роли и матрица permissions.',
  },
  { icon: Bot, title: 'AI-чат', text: 'Стриминг по SSE, tool calling, смена провайдера одной переменной.' },
  { icon: FileSearch, title: 'RAG', text: 'Загрузите документ — ответы приходят со ссылками на фрагменты.' },
  { icon: Plug, title: 'MCP', text: 'Tools внешних MCP-серверов доступны модели наравне с локальными.' },
  { icon: ListChecks, title: 'Фоновые задачи', text: 'Очередь с retry, прогресс задач в реальном времени.' },
  { icon: ScrollText, title: 'Аудит', text: 'Кто, что и когда сделал — в журнале с фильтрами.' },
]

export default function LandingPage() {
  const authed = useAuthStore((s) => s.status === 'authenticated')
  const Logo = brand.logo
  return (
    <div className="min-h-screen">
      <ApiBanner />
      <header className="mx-auto flex h-16 max-w-5xl items-center justify-between px-4">
        <span className="flex items-center gap-2 font-semibold">
          <Logo className="size-5 text-primary" /> {brand.name}
        </span>
        <nav className="flex gap-2">
          {authed ? (
            <Button asChild>
              <Link to="/dashboard">Открыть приложение</Link>
            </Button>
          ) : (
            <>
              <Button asChild variant="ghost">
                <Link to="/login">Войти</Link>
              </Button>
              <Button asChild>
                <Link to="/register">Регистрация</Link>
              </Button>
            </>
          )}
        </nav>
      </header>
      <main className="mx-auto max-w-5xl px-4 pb-20">
        <section className="py-16 text-center md:py-24">
          <h1 className="mx-auto max-w-3xl text-4xl font-bold tracking-tight md:text-5xl">{brand.tagline}</h1>
          <p className="mx-auto mt-5 max-w-2xl text-lg text-muted-foreground">{brand.description}</p>
          <div className="mt-8 flex justify-center gap-3">
            <Button asChild size="lg">
              <Link to={authed ? '/dashboard' : '/register'}>Начать</Link>
            </Button>
            <Button asChild size="lg" variant="outline">
              <Link to={authed ? '/chat' : '/login'}>Попробовать чат</Link>
            </Button>
          </div>
        </section>
        <section className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {features.map(({ icon: Icon, title, text }) => (
            <Card key={title}>
              <CardHeader>
                <Icon className="mb-2 size-6 text-primary" />
                <CardTitle>{title}</CardTitle>
                <CardDescription>{text}</CardDescription>
              </CardHeader>
            </Card>
          ))}
        </section>
      </main>
    </div>
  )
}
