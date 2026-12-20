.PHONY: deb rpm build backend frontend run dev test
build: backend frontend
backend:  # Helper braucht cgo + libpam0g-dev; der Web-Dienst baut auch ohne cgo
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ../bin/dockpitd ./cmd/dockpitd
	cd backend && go build -buildmode=pie -trimpath -ldflags "-s -w" -o ../bin/dockpit-helper ./cmd/dockpit-helper
test:
	cd backend && go vet ./... && go test ./...
frontend:
	cd frontend && npm ci && npx ng build
dev:  # siehe README: Helper (sudo) + Web-Dienst + "cd frontend && npx ng serve"
	@echo "1) sudo ./bin/dockpit-helper -socket /run/dockpit-dev/helper.sock -client-user $$USER"
	@echo "2) ./bin/dockpitd -helper-socket /run/dockpit-dev/helper.sock"
	@echo "3) cd frontend && npx ng serve"
deb: build
	sh ./packaging/build-deb.sh
rpm: build  # experimentell (Fedora), braucht rpmbuild
	sh ./packaging/build-rpm.sh
