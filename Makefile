# ==========================================
# CHARGEMENT DU FICHIER .env
# ==========================================
# Vérifie si le fichier .env existe
ifneq (,$(wildcard ./.env))
    # Inclut le fichier .env
    include .env
    # Exporte toutes les variables pour qu'elles soient dispo dans les commandes
    export
endif

# ==========================================
# COULEURS POUR LE TERMINAL
# ==========================================
YELLOW := $(shell tput setaf 3)
GREEN  := $(shell tput setaf 2)
RESET  := $(shell tput sgr0)
TF_DIR     := infrastructure

.PHONY: help install-deps tf-init tf-plan tf-apply run deploy clean

help:
	@echo "$(YELLOW)Commandes disponibles :$(RESET)"
	@echo "  $(GREEN)make install-deps$(RESET) : Installe les dépendances Go"
	@echo "  $(GREEN)make tf-init$(RESET)     : Initialise Terraform"
	@echo "  $(GREEN)make tf-plan$(RESET)     : Affiche le plan Terraform"
	@echo "  $(GREEN)make tf-apply$(RESET)    : Applique l'infrastructure sur GCP"
	@echo "  $(GREEN)make run$(RESET)         : Lance l'application en local"
	@echo "  $(GREEN)make deploy$(RESET)      : Déploie l'API sur Cloud Run via Cloud Build"
	@echo "  $(GREEN)make clean$(RESET)       : Nettoie les fichiers temporaires"

# ==========================================
# INSTALLATION & GO
# ==========================================
install-deps:
	@echo "$(YELLOW)Installation des dépendances Go...$(RESET)"
	go mod tidy
	go get github.com/joho/godotenv
	go get cloud.google.com/go/firestore

run:
	@echo "$(YELLOW)Lancement de l'application en local...$(RESET)"
	@test -f .env || echo "$(YELLOW)Warning: Fichier .env manquant !$(RESET)"
	GOOGLE_CLOUD_PROJECT=$(PROJECT_ID) go run main.go

# ==========================================
# TERRAFORM
# ==========================================
tf-init:
	@echo "$(YELLOW)Initialisation de Terraform...$(RESET)"
	terraform -chdir=$(TF_DIR) init

tf-plan:
	@echo "$(YELLOW)Planification de l'infrastructure pour $(PROJECT_ID)...$(RESET)"
	terraform -chdir=$(TF_DIR) plan -var="project_id=$(PROJECT_ID)" -var="region=$(REGION)"

tf-apply:
	@echo "$(YELLOW)Déploiement de l'infrastructure sur $(PROJECT_ID)...$(RESET)"
	terraform -chdir=$(TF_DIR) apply -var="project_id=$(PROJECT_ID)" -var="region=$(REGION)" -auto-approve

# ==========================================
# DÉPLOIEMENT APP
# ==========================================
deploy:
	@echo "$(YELLOW)Déploiement de $(SERVICE_NAME) sur Cloud Run...$(RESET)"
	gcloud run deploy $(SERVICE_NAME) \
		--source . \
		--project $(PROJECT_ID) \
		--region $(REGION) \
		--service-account victron-api-sa@$(PROJECT_ID).iam.gserviceaccount.com \
		--no-allow-unauthenticated \
		--min-instances 0 \
		--max-instances 1 \
		--cpu-throttling \
		--quiet

# ==========================================
# NETTOYAGE
# ==========================================
clean:
	@echo "$(YELLOW)Nettoyage...$(RESET)"
	rm -rf $(TF_DIR)/terraform.tfstate* $(TF_DIR)/.terraform/ $(TF_DIR)/.terraform.lock.hcl