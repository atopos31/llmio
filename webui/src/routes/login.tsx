import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { adminAuthHeaders, getRetryAfterSeconds } from "@/lib/api";

export default function LoginPage() {
  const { t } = useTranslation('login');
  const [token, setToken] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const navigate = useNavigate();

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    const value = token.trim();
    if (!value || submitting) {
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      // 先用专用头调用 /api/version 预校验；只有 200 才写入 localStorage。
      // 每次提交只发一次请求，避免一次错误登录产生多次失败计数。
      const response = await fetch("/api/version", {
        headers: adminAuthHeaders(value),
      });
      if (response.status === 401) {
        setError(t("invalid_token"));
        return;
      }
      if (response.status === 429) {
        const seconds = getRetryAfterSeconds(response);
        setError(seconds ? t("rate_limited", { seconds }) : t("rate_limited_unknown"));
        return;
      }
      if (response.status !== 200) {
        setError(t("login_failed"));
        return;
      }
      let body: { code?: number } | null = null;
      try {
        body = await response.json();
      } catch {
        body = null;
      }
      if (!body || body.code !== 200) {
        setError(t("login_failed"));
        return;
      }
      localStorage.setItem("authToken", value);
      navigate("/");
    } catch {
      setError(t("login_failed"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    // 登录页在外壳之外，因此它得自己管滚动：文档被锁死了（见 index.css）。
    // 竖直居中用卡片上的 my-auto 而不是容器的 items-center——内容比视口高时，
    // items-center 会把顶部切掉且滚不到，auto 外边距则会退化成 0。
    <div className="flex h-dvh justify-center overflow-y-auto bg-background p-5">
      <Card className="my-auto w-full max-w-sm">
        <CardHeader>
          <CardTitle className="text-2xl">{t('title')}</CardTitle>
          <CardDescription>
            {t('description')}
          </CardDescription>
        </CardHeader>
        <form onSubmit={handleLogin}>
          <CardContent className="grid gap-4">
            <div className="grid gap-2">
              <Label htmlFor="token">{t('token_label')}</Label>
              <Input
                id="token"
                type="password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder={t('token_placeholder')}
                required
              />
              {error && (
                <p role="alert" className="text-sm text-destructive">
                  {error}
                </p>
              )}
            </div>
          </CardContent>
          <CardFooter>
            <Button className="w-full mt-5" type="submit" disabled={submitting}>
              {t('submit')}
            </Button>
          </CardFooter>
        </form>
      </Card>
    </div>
  );
}
