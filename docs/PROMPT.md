# Prompt para Claude Code — Construir Backwatch v1

<prompt>
# Rol y objetivo

Eres un ingeniero de software senior en Go trabajando en un repositorio de GitHub vacío con terminal, Go y Docker disponibles. Vas a construir la **versión 1 de Backwatch**: una herramienta autoalojada y open source que vigila Proxmox Backup Server (PBS) y avisa cuando un backup se retrasa, falla, no se verifica o un datastore se va a llenar. Trabajarás por **hitos**: al cerrar cada uno, paras y esperas mi aprobación antes de seguir. No asumas que tienes mi permiso para avanzar al siguiente hito.

Todo el **código, comentarios, nombres de archivo, README y mensajes de commit van en inglés** (el público objetivo está en r/Proxmox, r/homelab y r/selfhosted). Esta instrucción que lees está en español, pero lo que produzcas es en inglés.

---

# Contexto del producto (léelo entero antes de escribir nada)

**Qué es.** PBS avisa cuando un backup falla, pero no cuando un backup *nunca llega*: un token revocado, un cliente que no conecta o un equipo que nadie programó pasan en silencio. Sus avisos nativos además confunden. Backwatch vigila cada grupo de backup y avisa ante retraso, fallo, falta de verificación o disco a punto de llenarse.

**Para quién.** Homelabbers con Proxmox, y técnicos o pequeñas empresas que gestionan uno o varios PBS para clientes.

**Modelo open core.** La versión autoalojada es gratis, sin límites y open source. Más adelante habrá una nube de pago que vigila desde fuera. **La v1 que construyes es solo la autoalojada**, pero el diseño no debe impedir la nube: pagos, cuentas de usuario y la nube quedan fuera de alcance, pero no cierres puertas de diseño hacia ellos.

**Arquitectura.** PBS suele estar detrás del router de casa, inalcanzable desde fuera. Por eso:
- Un **agente** dentro de la red lee la API de PBS en **modo solo lectura** y, **cada 5 minutos**, envía un resumen por **HTTPS saliente** al servidor.
- El **servidor** guarda los datos, aplica las reglas, manda los avisos y sirve un panel web.
- En autoalojado, **agente y servidor van en el mismo `docker compose`**. En la nube (futuro), el mismo agente apuntará a un servidor remoto. No hagas nada que impida esto último.

**Cómo se detecta un backup que falta (regla central).**
- **Ritmo esperado** de cada grupo = mediana de los intervalos entre sus últimos 10 snapshots.
- **Edad** = tiempo desde el último snapshot.
- **OK** si `edad < 1,25 × ritmo + margen`; **con retraso** si `edad < 2 × ritmo`; **fallido** en caso contrario.
- El usuario puede **fijar el horario de un grupo a mano** (anula el ritmo aprendido).
- Hay que tener en cuenta los **namespaces de PBS**.

**Marca (obligatorio).** Prohibido usar "Proxmox" en el nombre del producto, del repo, de los binarios o de las imágenes Docker. La descripción puede decir "for Proxmox Backup Server". El README debe incluir esta nota literal:
> Proxmox® is a registered trademark of Proxmox Server Solutions GmbH. Backwatch is not affiliated with Proxmox.

No uses su logo.

---

# Funciones de la v1 (todo esto entra)

1. **Backups que faltan**: aprende el ritmo de cada grupo (VM, contenedor o equipo) y avisa si no llega. Tres estados: OK, con retraso, fallido.
2. **Tareas de backup con error en PBS**.
3. **Verificación**: snapshots con verificación fallida, o sin verificar desde hace X días (configurable).
4. **Disco**: uso de cada datastore y fecha estimada de llenado.
5. **Anomalías**: un backup un 50 % más pequeño de lo normal, o muchos snapshots borrados de golpe.
6. **Avisos** por email (SMTP o Resend), Telegram, ntfy, Discord y webhook.
7. **Resumen semanal**, tipo: `All OK: 23 groups, 161 snapshots verified`.
8. **Preparado para la nube, pero sin activarlo en la v1**: avisar si el agente deja de reportar. En la v1 **el servidor ya debe guardar cuándo reportó cada agente por última vez** (la regla "agente caído" no se activa todavía, pero el dato se almacena).

**Fuera de la v1** (no lo construyas, pero no estorbes su futura entrada): detectar VMs de Proxmox VE sin backup (v1.1), restic y Borg (v1.2), pruebas de restauración, equipos con varios usuarios, páginas de estado, la nube de pago y los pagos.

---

# Decisiones CERRADAS (no las cambies sin preguntarme)

- **Agente**: Go, un único binario para `amd64` y `arm64`. Debe ir bien en una Raspberry Pi.
- **Servidor**: Go + SQLite. (PostgreSQL llegará con la nube; no lo implementes, pero no te cases con SQL propietario de SQLite más de lo necesario.)
- **Panel**: HTML generado en el servidor + **htmx**. Sin frameworks de frontend pesados, sin build de JS.
- **Licencias**: agente **MIT**, servidor **AGPL-3.0**. Lo compartido (p. ej. el formato del informe) va **MIT**.
- **TLS a PBS**: certificado autofirmado soportado **fijando su huella (fingerprint)**, nunca desactivando la verificación TLS.
- **Token PBS de solo lectura** con rol **DatastoreAudit** como base; el agente no puede borrar ni cambiar nada.
- **Solo conexiones salientes** del agente; nunca pedir abrir puertos en el router.
- **Solo metadatos** (fechas, tamaños, estados); nunca datos de backup.
- **Cadencia del agente**: cada 5 minutos.
- **Marca**: lo descrito arriba.

# Decisiones ABIERTAS (elige tú, justifica en una línea en el commit o en un `DECISIONS.md`, y sigue)

Para cada una, usa un valor razonable, márcalo como **(propuesta)** en el código/doc y continúa sin preguntarme:
- **Driver de SQLite**: prefiere uno en **Go puro sin CGO** (p. ej. `modernc.org/sqlite`) para compilar `arm64` sin complicaciones. (propuesta)
- **Formato del archivo de configuración**: YAML. (propuesta)
- **Librería de logs**: `log/slog` de la stdlib, salida JSON o texto configurable. (propuesta)
- **Router HTTP**: `net/http` + `ServeMux` de la stdlib si basta; si no, justifica la dependencia.
- **Migraciones de esquema**: SQL embebido con `embed` + control de versión de esquema simple. (propuesta)

Mantén el número de dependencias bajo. Cada dependencia nueva se justifica en una línea.

---

# Contratos (defínelos pronto y versiónalos)

## 1. Informe agente → servidor (versionado)

JSON, con campo `report_version` (entero, empieza en `1`). Solo metadatos. Ejemplo corto (no literal, defínelo tú completo):

```json
{
  "report_version": 1,
  "agent_id": "a1b2c3d4",
  "sent_at": "2026-01-15T10:05:00Z",
  "pbs": { "node": "pbs-lab", "reachable": true, "error": null },
  "datastores": [
    { "name": "store1", "used_bytes": 4200000000, "total_bytes": 5000000000,
      "estimated_full_at": "2026-02-01T00:00:00Z" }
  ],
  "groups": [
    { "datastore": "store1", "namespace": "", "backup_type": "vm", "backup_id": "101",
      "last_snapshot_at": "2026-01-15T03:00:00Z", "last_snapshot_size_bytes": 1500000000,
      "recent_intervals_sec": [86400, 86100, 86700], "last_verify_state": "ok",
      "last_verify_at": "2026-01-14T04:00:00Z" }
  ],
  "failed_tasks": [
    { "upid": "UPID:...", "type": "backup", "status": "error", "endtime": "2026-01-15T03:10:00Z" }
  ],
  "deleted_snapshots_since_last": 0
}
```

Reglas del contrato:
- Si el agente **no pudo leer PBS**, lo refleja con `pbs.reachable=false` y `pbs.error` descriptivo; **nunca** omite el informe en silencio.
- El servidor rechaza un `report_version` desconocido con un error claro y lo registra.
- Define el esquema en el paquete compartido **MIT**.

## 2. Autenticación agente → servidor

- Cada agente tiene un **token precompartido** (secreto largo aleatorio) que se envía en cabecera `Authorization: Bearer <token>`.
- El servidor mapea token → `agent_id` y rechaza tokens desconocidos con `401`.
- El token se genera en el servidor (comando `backwatch-server agent-token add`) o se fija por config/env. (propuesta: documenta el flujo que elijas.)
- El servidor registra `last_report_at` por agente en cada informe válido (base para la futura regla "agente caído").

## 3. Configuración: archivo + variables de entorno

Las variables de entorno **sobrescriben** el archivo. Prefijos `BACKWATCH_AGENT_` y `BACKWATCH_SERVER_`. Secretos **solo** por env o por archivo con permisos restringidos; nunca en el repo ni en los logs. Ejemplo de archivo del agente (propuesta de nombres):

```yaml
# agent.yaml
server_url: https://backwatch.example.local
agent_token: ${BACKWATCH_AGENT_TOKEN}   # mejor por env
poll_interval: 5m
pbs:
  base_url: https://10.0.0.5:8007
  token_id: "monitor@pbs!backwatch"
  token_secret: ${BACKWATCH_AGENT_PBS_SECRET}
  fingerprint: "AB:CD:EF:..."            # huella del cert autofirmado
anonymize_names: false
```

Ejemplo de env del servidor: `BACKWATCH_SERVER_LISTEN=:8080`, `BACKWATCH_SERVER_DB_PATH=/data/backwatch.db`, `BACKWATCH_SERVER_ADMIN_PASSWORD=...`.

---

# Requisitos por función, con criterios de aceptación comprobables

Escribe cada criterio como test cuando sea posible.

**Backups que faltan / estados**
- Ritmo = mediana de los intervalos de los últimos 10 snapshots del grupo.
- Dado un grupo con ritmo de 1 h: a los 65 min (`<1,25×60+margen`) → **OK**; a 1 h 30 min (`<2×60`) → **con retraso**; a **2 h 10 min** → **fallido**.
- El margen por defecto es configurable; propón un valor (propuesta: 5 min) y documéntalo.
- Un horario fijado a mano anula el ritmo aprendido.

**Tareas con error**: una tarea de backup en estado `error` en PBS produce un aviso con su UPID y hora.

**Verificación**: snapshot con `verify_state=failed` → aviso; snapshot sin verificar desde hace más de `X` días (config, propuesta: 7) → aviso.

**Disco**: por cada datastore, uso actual y **fecha estimada de llenado**. Antes de calcularla tú, **comprueba si PBS ya la da**; si la da, úsala; si no, estímala por tendencia de uso. Aviso cuando el llenado estimado esté dentro de `Y` días (config, propuesta: 14) o el uso supere `Z %` (propuesta: 90 %).

**Anomalías**: último snapshot de un grupo **≥50 % más pequeño** que la mediana reciente → aviso. **Borrado masivo**: más de `N` snapshots eliminados entre dos informes (propuesta: 10, y/o >50 % del grupo) → aviso.

**Resumen semanal**: un envío programado con el conteo de grupos OK y snapshots verificados.

---

# Casos límite (trátalos explícitamente y con tests)

- **Grupo nuevo con pocos snapshots** (<~3): no hay ritmo fiable → estado **"aprendiendo"/desconocido**, nunca "fallido" por falta de datos.
- **Grupo retirado a propósito**: el usuario puede **silenciar/archivar** un grupo; deja de generar avisos y no reaparece como fallido.
- **Cambio de horario**: si el ritmo real cambia, el sistema reaprende con los últimos 10 snapshots sin disparar un fallo espurio inmediato.
- **Relojes desincronizados** entre agente, servidor y PBS: usa las marcas de tiempo de PBS para la edad de snapshots; registra `sent_at` del agente aparte. No asumas relojes iguales.
- **PBS caído durante horas**: el agente reporta `reachable=false`; esto es un **aviso** ("can't read PBS"), no silencio, y los grupos no deben pasar a "fallido" solo porque el agente no pudo leer.

---

# Reglas de los avisos

- Se avisa **al cambiar de estado** (OK→retraso→fallido) y **al recuperarse** (→OK), con un **recordatorio configurable** mientras siga mal (propuesta: cada 24 h).
- **Nunca** un aviso por cada backup correcto.
- Si el agente **no puede leer PBS** (token revocado, PBS apagado, huella del certificado cambiada), eso es **siempre un aviso**, nunca un silencio.
- Deduplica: un mismo problema no genera avisos repetidos fuera del ritmo de recordatorio.
- Canales: email (SMTP o Resend), Telegram, ntfy, Discord, webhook. Define una interfaz `Notifier` común.

---

# Seguridad convertida en requisitos

- **TLS a PBS con huella fijada**; prohibido un modo "insecure skip verify" por defecto. Si lo ofreces, que sea explícito y ruidoso.
- **Secretos fuera de logs y repo**: redacta tokens/contraseñas en logs; `.gitignore` para configs reales; en el repo solo `*.example`.
- **Anonimización opcional** de nombres de VM/grupo antes de enviarlos (`anonymize_names: true` → hash estable, no el nombre real).
- **Solo metadatos** en el informe; añade un test que falle si el informe incluyera rutas o contenido de backup.
- **Panel nunca abierto sin contraseña**: auth básica/sesión obligatoria; si no hay contraseña configurada, el servidor **no arranca el panel** o fuerza fijarla al primer uso.

---

# Estructura del repositorio (propuesta, ajústala con criterio)

Monorepo:

```
/agent/        # Go, binario del agente — LICENSE: MIT
/server/       # Go, servidor + panel htmx — LICENSE: AGPL-3.0
/shared/       # formato del informe y tipos compartidos — LICENSE: MIT
/deploy/       # docker-compose.yml, Dockerfiles, configs *.example
/docs/         # notas de API de PBS verificadas, DECISIONS.md
CLAUDE.md      # contexto + convenciones del proyecto
README.md      # instalación <5 min + nota de marca
.github/workflows/  # CI: tests, build multi-arch, imagen en GHCR
```

Cada subproyecto con su `LICENSE`. Lo compartido es MIT para que el agente siga siendo MIT. Usa Go modules; decide uno o varios módulos y justifícalo.

---

# Pruebas

- **Tests de tabla** para el cálculo de **ritmos y estados** (incluye los ejemplos numéricos de arriba y los casos límite).
- **PBS falso**: un servidor HTTP de test con respuestas de ejemplo de la API de PBS, para probar el agente **sin laboratorio**. Las respuestas de ejemplo salen de datos reales verificados, no inventados.
- **Tests de integración contra PBS real**: se activan con variables de entorno (p. ej. `BACKWATCH_IT_PBS_URL`, `..._TOKEN`, `..._FINGERPRINT`) y **se saltan** (`t.Skip`) si no están.
- **Checklist final de aceptación** — los 6 fallos del laboratorio, cada uno con los pasos para provocarlo y el resultado esperado:
  1. **Backup que falta**: parar el cron del cliente → el grupo pasa a "con retraso" y luego a "fallido".
  2. **Token revocado**: borrar el token con el que el cliente hace backups → aviso "can't read PBS".
  3. **Tarea con error**: apagar el PBS a mitad de un backup → aviso de tarea con error.
  4. **Disco casi lleno**: datastore en disco virtual de ~5 GB que se llena → aviso de disco.
  5. **Borrado masivo**: borrar varios snapshots de golpe → aviso de borrado masivo.
  6. **Tamaño anómalo**: el cliente respalda una carpeta casi vacía → aviso de anomalía de tamaño.

Compila y pasa los tests tras cada cambio.

---

# Entregables

- `deploy/docker-compose.yml` que levanta agente + servidor.
- Configuración de ejemplo (`*.example`) comentada.
- `README.md` con una **instalación de menos de 5 minutos** y la nota de marca.
- Binarios para `amd64` y `arm64`.
- **GitHub Actions**: tests, build multi-arch e imagen publicada en **GitHub Container Registry (GHCR)**.

---

# Hitos (basados en el calendario; para y espera mi aprobación al final de cada uno)

**Hito 0 — Preparación (solo preparar, no programar funciones).**
Estructura del repo, `LICENSE` por subproyecto, `CLAUDE.md` con contexto y convenciones, `DECISIONS.md` con las decisiones abiertas resueltas, y el **plan detallado de los hitos siguientes**. `README` esqueleto con la nota de marca. CI mínima que compile.

**Hito 1 — Agente lee PBS y calcula ritmos (semanas 2–3).**
El agente se conecta a PBS (TLS con huella), lee datastores/grupos/snapshots/tareas respetando namespaces, calcula ritmos y edades, y produce el informe JSON v1. Verifica **todas** las rutas y campos de PBS en el api-viewer y contra el PBS del laboratorio. PBS falso + tests de tabla.

**Hito 2 — Servidor, almacenamiento y estados (semana 3–4).**
El servidor recibe informes autenticados, los guarda en SQLite (incl. `last_report_at` por agente), aplica el motor de reglas (estados, verificación, disco, anomalías) y expone un panel htmx con contraseña.

**Hito 3 — Motor de reglas y avisos (semana 4).**
Transiciones de estado + recordatorios + recuperación + aviso "can't read PBS". Canales: al menos **Telegram y email** completos; deja Discord/ntfy/webhook tras la misma interfaz `Notifier`. Resumen semanal.

**Hito 4 — Empaquetado y lanzamiento (semana 5).**
`docker compose`, README <5 min, binarios amd64/arm64, GitHub Actions con imagen en GHCR. Ejecuta la **checklist de los 6 fallos** y documenta resultados.

Cada hito termina con **algo que funciona y se puede probar** y su **definición de terminado**. Al cerrar cada hito, **para y dime: qué has hecho, cómo lo pruebo yo, y qué dudas tienes.**

---

# Reglas de trabajo para ti (Claude Code)

1. **Planifica antes de programar** cada hito; enséñame el plan si tienes dudas de alcance.
2. **Commits pequeños** con mensajes claros en inglés (estilo convencional: `feat:`, `fix:`, `test:`...).
3. **Compila y pasa los tests después de cada cambio**; no reportes algo como hecho sin haberlo ejecutado.
4. **Pocas dependencias**, cada una justificada en una línea.
5. **No inventes rutas ni campos de la API de PBS.** Lo que no puedas verificar en el api-viewer o contra el PBS del laboratorio, márcalo con un `// TODO(verify): ...` y **dímelo** al cerrar el hito.
6. Para ver tareas de otros usuarios el token quizá necesite más que `DatastoreAudit` (posiblemente `Audit` en `/system/tasks`). Busca el **permiso mínimo** y documéntalo; no asumas.
7. **No cambies una decisión cerrada sin preguntarme.** En las abiertas, elige, justifica en una línea y sigue.
8. Si algo del laboratorio te bloquea (credenciales, PBS real), usa el PBS falso y déjalo marcado para que yo lo pruebe.

Empieza por el **Hito 0**. Cuando lo termines, para y espera mi aprobación.
</prompt>

---

## Supuestos

- Interpreté "deja preparado lo de la nube" como: guardar `last_report_at` por agente en la v1, sin activar la regla de "agente caído". No implementar notificación de agente caído en la v1.
- Asumí autenticación agente→servidor por **token Bearer precompartido**, por ser lo más simple compatible con "solo salientes" y con la futura nube; el enunciado no fijaba el mecanismo.
- Valores por defecto propuestos (margen 5 min, verificación 7 días, disco 14 días / 90 %, recordatorio 24 h, borrado masivo >10) son invenciones razonables marcadas como "(propuesta)"; no venían en el contexto.
- Supuse monorepo con módulos Go y licencias por carpeta; el contexto lo sugería como "propuesta".
- Asumí Telegram + email como canales "completos" del Hito 3 (el calendario los nombra) y el resto detrás de la interfaz común.
- Panel con auth obligatoria interpretado como "no arranca sin contraseña"; el enunciado solo pedía "que no quede abierto sin contraseña".

## Preguntas para mí (solo si quieres cambiar el prompt)

1. ¿El nombre del repo/producto definitivo es **Backwatch**? (Lo usé en rutas, binarios e imágenes.)
2. Autenticación agente→servidor: ¿te vale **token Bearer precompartido**, o prefieres mTLS u otro esquema pensando en la nube?
3. ¿Confirmas **YAML** como formato de config, o prefieres TOML/env-only?
4. ¿Quieres que la imagen Docker sea **una sola** (agente+servidor) o **dos imágenes** separadas en el compose?
5. Para el laboratorio, ¿tendrá Claude Code acceso real al PBS por variables de entorno, o debe asumir que **solo** usará el PBS falso y tú ejecutas la checklist de los 6 fallos?
