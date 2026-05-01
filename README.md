# VRM Solar Optimization API

API Go déployée sur **Google Cloud Run** qui optimise la gestion d'une installation solaire Victron en fonction des prévisions météo et des couleurs EDF Tempo.

## Vue d'ensemble

L'API expose un endpoint `/optimize` appelé périodiquement par **Node-RED** (tournant sur un Raspberry Pi / Venus OS). En fonction de l'heure, de la saison, du SoC actuel de la batterie, de la couleur Tempo du jour et du lendemain, et des prévisions d'ensoleillement, elle retourne les actions à appliquer :

- **Mode batterie** Victron (`BatteryLife Optimized` ou `KeepCharged`)
- **SoC minimum** à maintenir
- **Chauffe-eau** ON/OFF

Les données externes (Tempo, météo) sont mises en cache dans **Firestore** pour limiter les appels API tiers.

## Architecture

```
Node-RED (Venus OS / RPi)
    │
    │  POST /optimize  (OIDC token)
    ▼
Cloud Run — victron-solar-optimizer  (Go)
    │
    ├── Firestore (cache Tempo + météo)
    ├── api-couleur-tempo.fr  (couleurs EDF Tempo)
    └── api.open-meteo.com   (prévisions solaires)
```

## Logique métier

### Mode Hiver (novembre → mars)

| Situation                   | SoC min           | Mode batterie | Chauffe-eau      |
| --------------------------- | ----------------- | ------------- | ---------------- |
| Jour Rouge aujourd'hui      | 20 %              | Optimized     | OFF (jour)       |
| Nuit + Demain Rouge/Inconnu | SoC actuel bloqué | KeepCharged   | ON si SoC ≥ 96 % |
| Nuit + Demain OK            | SoC actuel bloqué | Optimized     | ON               |
| Jour classique              | SoC actuel bloqué | Optimized     | OFF              |

### Mode Été (avril → octobre)

| Situation                            | Chauffe-eau               |
| ------------------------------------ | ------------------------- |
| Pic solaire + ensoleillement ≥ seuil | ON                        |
| Pic solaire + ensoleillement < seuil | OFF                       |
| Nuit + demain ensoleillé             | OFF (attendre le solaire) |
| Nuit + demain couvert                | ON (charge secteur)       |

**Pic solaire** : fenêtre horaire variable selon le mois (ex. 10h30–16h30 en été).

## Prérequis

- [Go](https://go.dev/dl/) ≥ 1.21
- [Terraform](https://developer.hashicorp.com/terraform/install) ≥ 1.5
- [Google Cloud CLI](https://cloud.google.com/sdk/docs/install) (`gcloud`) authentifié
- Un projet Google Cloud avec la facturation activée

## Développement local

### 1. Cloner et installer les dépendances

```bash
git clone <repo-url>
cd vrm-solar-optimization-api
make install-deps
```

### 2. Configurer le fichier `.env`

Copier le `.env` existant et adapter les valeurs :

```bash
cp .env .env.local
```

| Variable             | Description                 | Défaut                    |
| -------------------- | --------------------------- | ------------------------- |
| `PORT`               | Port d'écoute HTTP          | `8080`                    |
| `PROJECT_ID`         | ID du projet Google Cloud   | —                         |
| `REGION`             | Région GCP                  | `europe-west1`            |
| `SERVICE_NAME`       | Nom du service Cloud Run    | `victron-solar-optimizer` |
| `HEURE_CREUSE_DEBUT` | Début des heures creuses    | `22`                      |
| `HEURE_CREUSE_FIN`   | Fin des heures creuses      | `6`                       |
| `SOLAR_THRESHOLD`    | Seuil solaire en MJ/m²      | `15.0`                    |
| `LATITUDE`           | Latitude de l'installation  | `45.035030`               |
| `LONGITUDE`          | Longitude de l'installation | `4.447166`                |

### 3. Authentification locale pour Firestore

```bash
gcloud auth application-default login
gcloud config set project victron-solar-optimizer
```

### 4. Lancer l'application

```bash
make run
```

L'API écoute sur `http://localhost:8080`.

### 5. Tester l'endpoint

```bash
curl -X POST http://localhost:8080/optimize \
  -H "Content-Type: application/json" \
  -d '{"currentSoc": 75}'
```

Réponse exemple (hiver, nuit, demain Rouge) :

```json
{
  "batteryLifeState": 9,
  "minimumSoc": 75,
  "waterHeaterOn": false,
  "reason": "HC - Demain Rouge : CE OFF (Priorité charge batterie)",
  "telegramMessage": "Aujourd'hui: Blanc. SoC bloqué à 75%.\nNuit + Demain Rouge : Mode Maintien (Charge secteur)."
}
```

## Déploiement de l'infrastructure (Terraform)

L'infrastructure Terraform crée sur GCP :

- Base de données **Firestore** (mode natif)
- Service **Cloud Run** (0–1 instance, CPU throttling)
- Compte de service `victron-api-sa` pour la Cloud Run (accès Firestore)
- Compte de service `node-red-sa` pour Node-RED (invocateur Cloud Run)

### Initialiser Terraform

```bash
make tf-init
```

### Prévisualiser les changements

```bash
make tf-plan
# PROJECT_ID et REGION sont lus depuis le .env
```

### Appliquer l'infrastructure

```bash
make tf-apply
```

À la fin, Terraform affiche l'URL de l'API et l'email du compte de service Node-RED :

```
cloud_run_url                   = "https://victron-solar-optimizer-xxxxx-ew.a.run.app"
node_red_service_account_email  = "node-red-sa@<project-id>.iam.gserviceaccount.com"
```

> **Note** : Terraform déploie une image placeholder Google (`cloudrun/container/hello`) à l'initialisation. Le premier `make deploy` écrasera cette image avec le code Go.

## Déploiement de l'application (Cloud Run)

```bash
make deploy
```

Cette commande utilise `gcloud run deploy --source .` qui :

1. Construit l'image Docker via **Cloud Build**
2. La pousse dans **Artifact Registry**
3. Déploie la nouvelle révision sur **Cloud Run**

> Requiert que `gcloud` soit authentifié et que Cloud Build soit activé sur le projet.

## Intégration Node-RED

L'API est protégée par IAM : seul le compte de service `node-red-sa` peut l'invoquer. Node-RED doit envoyer un **token OIDC** dans l'en-tête `Authorization`.

### Générer une clé JSON pour Node-RED

C'est déjà fait. Si besoin, aller sur : https://console.cloud.google.com/iam-admin/serviceaccounts/details/102640374851225629526/keys?project=vrm-solar-optimization

```bash
gcloud iam service-accounts keys create node-red-key.json \
  --iam-account=node-red-sa@<PROJECT_ID>.iam.gserviceaccount.com
```

## Référence API

### `POST /optimize`

**Corps de la requête** (optionnel) :

```json
{
  "currentSoc": 75.5
}
```

| Champ        | Type  | Description                                  |
| ------------ | ----- | -------------------------------------------- |
| `currentSoc` | float | SoC actuel de la batterie en % (défaut : 20) |

**Réponse** :

```json
{
  "batteryLifeState": 10,
  "minimumSoc": 75,
  "waterHeaterOn": false,
  "reason": "Hiver Jour : CE OFF",
  "telegramMessage": "Aujourd'hui: Blanc. SoC bloqué à 75%.\nDemain Bleu : Mode Optimisé."
}
```

| Champ              | Type        | Description                                     |
| ------------------ | ----------- | ----------------------------------------------- |
| `batteryLifeState` | int \| null | `9` = KeepCharged, `10` = BatteryLife Optimized |
| `minimumSoc`       | int \| null | SoC minimum à configurer sur le Victron (%)     |
| `waterHeaterOn`    | bool        | Activer ou non le chauffe-eau                   |
| `reason`           | string      | Raison de la décision (logs internes)           |
| `telegramMessage`  | string      | Message formaté pour notification Telegram      |

## Cache Firestore

| Collection      | Document | TTL                           | Contenu                                  |
| --------------- | -------- | ----------------------------- | ---------------------------------------- |
| `victron_cache` | `tempo`  | 6h (15 min si demain inconnu) | Couleurs Tempo aujourd'hui/demain        |
| `victron_cache` | `meteo`  | 4h                            | Prévisions rayonnement solaire (7 jours) |

## Nettoyage

Supprimer les fichiers Terraform locaux :

```bash
make clean
```

Détruire l'infrastructure GCP :

```bash
terraform -chdir=infrastructure destroy -var="project_id=<PROJECT_ID>"
```
