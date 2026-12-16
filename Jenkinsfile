pipeline {
    agent { label 'compile-linux-docker' }

    options {
        skipDefaultCheckout(true)
        disableConcurrentBuilds(abortPrevious: true)
        timeout(time: 45, unit: 'MINUTES')
        buildDiscarder(logRotator(numToKeepStr: '15', artifactNumToKeepStr: '8'))
    }

    stages {
        stage('Checkout') {
            steps {
                deleteDir()
                checkout scm
                script {
                    String buildId = sh(returnStdout: true, script: 'cat /proc/sys/kernel/random/uuid').trim()
                    env.COMPILE_CI_IMAGE = "compile-wails-ci:${buildId}"
                }
            }
        }
        stage('Build and test') {
            steps {
                sh '''
                    docker build --target runtime -t "$COMPILE_CI_IMAGE" .
                    bash docker/smoke-test.sh "$COMPILE_CI_IMAGE"
                    docker buildx build --target artifacts --output type=local,dest=output/linux .
                    cd output/linux
                    sha256sum ./*.deb ./*.tar.gz > SHA256SUMS.txt
                '''
            }
        }
        stage('Archive') {
            steps {
                archiveArtifacts artifacts: 'output/linux/*.deb,output/linux/*.tar.gz,output/linux/SHA256SUMS.txt', fingerprint: true
            }
        }
    }

    post {
        always {
            sh 'if [ -n "${COMPILE_CI_IMAGE:-}" ]; then docker image rm "$COMPILE_CI_IMAGE" || true; fi'
        }
    }
}
