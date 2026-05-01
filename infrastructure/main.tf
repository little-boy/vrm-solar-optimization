terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 5.0"
    }
  }
}

# ==========================================
# 1. Configuration du Provider & Variables
# ==========================================
variable "project_id" {
  description = "L'ID de ton projet Google Cloud"
  type        = string
  # Tu peux décommenter la ligne ci-dessous et mettre ton ID, ou le passer en ligne de commande
  # default = "TON_PROJET_ID" 
}

variable "region" {
  description = "La région de déploiement"
  type        = string
  default     = "europe-west1" # Belgique (très bien pour la France)
}

provider "google" {
  project = var.project_id
  region  = var.region
}

# ==========================================
# 2. Activation des APIs Google Cloud
# ==========================================
resource "google_project_service" "firestore_api" {
  service            = "firestore.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "cloudrun_api" {
  service            = "run.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "iam_api" {
  service            = "iam.googleapis.com"
  disable_on_destroy = false
}

# ==========================================
# 3. Comptes de Service (IAM)
# ==========================================
# Compte de service pour l'API (Cloud Run)
resource "google_service_account" "api_sa" {
  account_id   = "victron-api-sa"
  display_name = "Victron API Service Account"
  description  = "Identité utilisée par la Cloud Run pour accéder à Firestore"
  depends_on   = [google_project_service.iam_api]
}

# Compte de service pour Node-RED
resource "google_service_account" "node_red_sa" {
  account_id   = "node-red-sa"
  display_name = "Node-RED Service Account"
  description  = "Identité utilisée par Node-RED pour appeler l'API"
  depends_on   = [google_project_service.iam_api]
}

# ==========================================
# 4. Base de données Firestore
# ==========================================
resource "google_firestore_database" "database" {
  project     = var.project_id
  name        = "(default)"
  location_id = var.region
  type        = "FIRESTORE_NATIVE"
  depends_on  = [google_project_service.firestore_api]
}

# Autoriser la Cloud Run à lire/écrire dans Firestore
resource "google_project_iam_member" "firestore_access" {
  project = var.project_id
  role    = "roles/datastore.user"
  member  = "serviceAccount:${google_service_account.api_sa.email}"
}

# ==========================================
# 5. Service Cloud Run
# ==========================================
resource "google_cloud_run_v2_service" "api_service" {
  name     = "victron-solar-optimizer"
  location = var.region
  ingress  = "INGRESS_TRAFFIC_ALL"

  template {
    service_account = google_service_account.api_sa.email
    
    scaling {
      min_instance_count = 0
      max_instance_count = 1
    }

    containers {
      # Terraform a besoin d'une image pour créer le service. 
      # On utilise une image publique Google par défaut pour l'initialisation.
      # Ensuite, tes déploiements `gcloud run deploy` (avec ton code Go) l'écraseront.
      image = "us-docker.pkg.dev/cloudrun/container/hello"

      resources {
        limits = {
          cpu    = "1000m"
          memory = "128Mi"
        }
        cpu_idle = true # Facturation Request-based (CPU Throttling)
      }

      # Variables d'environnement (remplace le .env en production)
      env {
        name  = "SOLAR_THRESHOLD"
        value = "20.0"
      }
      env {
        name  = "HEURE_CREUSE_DEBUT"
        value = "22"
      }
      env {
        name  = "HEURE_CREUSE_FIN"
        value = "6"
      }
      env {
        name  = "LATITUDE"
        value = "45.035030"
      }
      env {
        name  = "LONGITUDE"
        value = "4.447166"
      }
    }
  }

  lifecycle {
    ignore_changes = [
      template[0].containers[0].image,
    ]
  }

  depends_on = [google_project_service.cloudrun_api]
}

# ==========================================
# 6. Sécurisation de l'API (Invocateur)
# ==========================================
# Autoriser UNIQUEMENT Node-RED à appeler la Cloud Run
resource "google_cloud_run_v2_service_iam_member" "invoker" {
  project  = var.project_id
  location = google_cloud_run_v2_service.api_service.location
  name     = google_cloud_run_v2_service.api_service.name
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.node_red_sa.email}"
}

# ==========================================
# 7. Outputs (Informations utiles)
# ==========================================
output "cloud_run_url" {
  description = "L'URL de ton API (à configurer dans Node-RED)"
  value       = google_cloud_run_v2_service.api_service.uri
}

output "node_red_service_account_email" {
  description = "L'email du compte de service de Node-RED"
  value       = google_service_account.node_red_sa.email
}